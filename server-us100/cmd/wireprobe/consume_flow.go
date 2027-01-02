package main

import (
	"context"
	"crypto/sha256"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/progression"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"time"
)

// useStackable answers CMD44. The client applies potion/recovery effects itself,
// while contract items also activate their account contract via NOTI 66.
func (w *worldSession) useStackable(p, rawFrame []byte) ([]outboundPacket, error) {
	if w == nil || w.role.ID == 0 || w.loot == nil {
		return nil, fmt.Errorf("item use before character selection")
	}
	r, e := protocol.DecodeUseStackable(p)
	if e != nil {
		return nil, e
	}
	if isCeraEventBox(r.Template) {
		return nil, fmt.Errorf("activity package requires box open")
	}
	if r.Template == catalog.PixelFatiguePotionTemplate || r.Template == protocol.LotusFinalBoxTemplate || r.Template == catalog.SpacetimeFinalReward || catalog.WisdomTicketBox(r.Template) {
		return nil, fmt.Errorf("legacy activity reward requires its own consumption route")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if isMonsterCollectionDisguise(r.Template) {
		bag, berr := inventory.ReadBag(w.role.State)
		if berr != nil {
			return nil, berr
		}
		owned := false
		for _, it := range bag.Items {
			if it.Slot == r.Slot && it.Template == r.Template && it.Amount > 0 {
				owned = true
				break
			}
		}
		if !owned {
			return nil, fmt.Errorf("monster collection disguise %d not owned at slot %d", r.Template, r.Slot)
		}
		ack, e := protocol.UseStackableSuccess(r)
		if e != nil {
			return nil, e
		}
		return []outboundPacket{{"mc_disguise_use_ack", 1, 44, ack}}, nil
	}
	if w.monsterCollection != nil {
		if _, ok := w.monsterCollection.PieceByStackable(r.Template); ok {
			key := ""
			if len(rawFrame) > 0 {
				key = fmt.Sprintf("consume44-mc/%d/%x", w.role.ID, sha256.Sum256(rawFrame))
			} else {
				key = fmt.Sprintf("consume44-mc/%d/%d/%d/%d", w.role.ID, r.Slot, r.Template, r.Instance)
			}
			var remaining uint32
			saved, applied, err := w.loot.Store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, key, "us100-mc-consume-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
				b, e := inventory.ReadBag(current.State)
				if e != nil {
					return nil, nil, e
				}
				idx := -1
				for i := range b.Items {
					if b.Items[i].Slot == r.Slot && b.Items[i].Template == r.Template && b.Items[i].Amount > 0 {
						idx = i
						break
					}
				}
				if idx < 0 {
					return nil, nil, fmt.Errorf("monster collection stackable %d not found at slot %d", r.Template, r.Slot)
				}
				if b.Items[idx].Amount <= 1 {
					remaining = 0
					b.Items = append(b.Items[:idx], b.Items[idx+1:]...)
				} else {
					b.Items[idx].Amount--
					remaining = b.Items[idx].Amount
				}
				updated, e := inventory.SaveBag(current.State, b)
				if e != nil {
					return nil, nil, e
				}
				rc, e := json.Marshal(map[string]any{"slot": r.Slot, "template": r.Template, "remaining": remaining})
				return updated, rc, e
			})
			if err != nil {
				return nil, err
			}
			saved.WireID = w.role.WireID
			w.role = saved
			ack, e := protocol.UseStackableSuccess(r)
			if e != nil {
				return nil, e
			}
			row := protocol.EmptySlotItem(r.Slot)
			if remaining > 0 {
				if b, berr := inventory.ReadBag(saved.State); berr == nil {
					for _, it := range b.Items {
						if it.Slot == r.Slot {
							row = inventory.BagItemRow(it)
							break
						}
					}
				}
			}
			update, e := protocol.US224InventoryUpdate([][protocol.CurrentItemRecordSize]byte{row})
			if e != nil {
				return nil, e
			}
			plan := []outboundPacket{
				{"item_use_ack", 1, 44, ack},
				{"item_use_inventory_updated", 0, 14, update},
			}
			if mcPkts, _ := w.grantMonsterCollectionStackable(ctx, r.Template, applied); len(mcPkts) > 0 {
				plan = append(plan, mcPkts...)
			}
			return plan, nil
		}
	}
	if w.expertJob != nil && w.expertJob.IsRecipeTemplate(r.Template) {
		return w.tryLearnExpertJobRecipe(ctx, r, rawFrame)
	}
	if character.IsSkillStyleLicense(r.Template) {
		return w.tryUseSkillStyleLicense(ctx, r)
	}
	key := ""
	if len(rawFrame) > 0 {
		key = fmt.Sprintf("consume44/%d/%x", w.role.ID, sha256.Sum256(rawFrame))
	}
	saved, receipt, applied, e := w.loot.ConsumeWithKey(ctx, w.role, r, key)
	if e != nil {
		return nil, e
	}
	ack, e := protocol.UseStackableSuccess(r)
	if e != nil {
		return nil, e
	}
	b, e := inventory.ReadBag(saved.State)
	if e != nil {
		return nil, e
	}
	// Emit only the single touched slot in NOTI 14 so potion presses do not
	// re-broadcast the entire inventory (and never fire unrelated acquire toasts).
	row := protocol.EmptySlotItem(r.Slot)
	if receipt.Remaining > 0 {
		for _, it := range b.Items {
			if it.Slot == r.Slot {
				row = inventory.BagItemRow(it)
				break
			}
		}
	}
	update, e := protocol.US224InventoryUpdate([][protocol.CurrentItemRecordSize]byte{row})
	if e != nil {
		return nil, e
	}
	w.role = saved
	plan := []outboundPacket{
		{"item_use_ack", 1, 44, ack},
		{"item_use_inventory_updated", 0, 14, update},
	}
	if kind, days, ok := directContractItem(r.Template); ok {
		if applied {
			if err := w.loot.Store.ExtendPremiumContracts(ctx, w.account, map[byte]int64{kind: days}); err != nil {
				return nil, err
			}
		}
		if cpkts, cerr := buildContractRefreshPackets(ctx, w.loot.Store, w.fatigue, w.account, w.role.ID, map[byte]bool{kind: true}); cerr == nil {
			plan = append(plan, cpkts...)
		}
	}
	if vkind, vtarget, ok := vaultUpgradeTarget(r.Template); ok && w.vaults != nil {
		if vpkts, verr := applyVaultUpgrade(ctx, w.vaults, w.account, w.role, vkind, vtarget, applied); verr == nil {
			plan = append(plan, vpkts...)
		}
	}
	if bonus, dur, ok := growthPotionEffect(r.Template); ok && applied && w.characters != nil && w.characters.Store != nil {
		until := time.Now().Add(dur).Unix()
		buffKey := fmt.Sprintf("expbuff44/%d/%x", w.role.ID, sha256.Sum256(rawFrame))
		if buffed, _, berr := w.characters.Store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, buffKey, "us100-exp-buff-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
			nextState, aerr := character.ApplyExpBuff(current.State, bonus, until)
			if aerr != nil {
				return nil, nil, aerr
			}
			receipt, _ := json.Marshal(map[string]any{"template": r.Template, "bonus": bonus, "until": until})
			return nextState, receipt, nil
		}); berr == nil {
			buffed.WireID = w.role.WireID
			w.role = buffed
		}
	}
	if fpPkts := fatigueRestorePackets(ctx, w.loot.Boosters, w.fatigue, w.account, w.role.ID, r.Template, applied, time.Now()); len(fpPkts) > 0 {
		plan = append(plan, fpPkts...)
	}
	if applied {
		plan = append(plan, w.checkTitleBookAfterItemUse(r.Template, 1)...)
		plan = append(plan, w.checkTitleBookServerConditions(ctx)...)
	}
	return plan, nil
}

// growthPotionEffect maps US100 Growth Potion templates to their PVF
// [exp bonus rate] (additive rate, e.g. 2.0 = +200% = 3x EXP) and duration.
func growthPotionEffect(tpl uint32) (float64, time.Duration, bool) {
	if bonus, dur, ok := inventory.LookupGrowthPotion(tpl); ok {
		return bonus, dur, true
	}
	switch tpl {
	case 50020670: // 3倍成长秘药[30分钟] (growth_potion.stk: [exp bonus rate] 2, [stat change duration] 1800000)
		return 2.0, 30 * time.Minute, true
	}
	return 0, 0, false
}

// useStackableAction answers CMD 507 (0x1fb) for [action type] consumables such as
// Event 619 Epic Drop Buff Elixirs (10326700..10326704) and other special waste items.
func (w *worldSession) useStackableAction(p, rawFrame []byte) ([]outboundPacket, error) {
	return w.useStackableActionAt(p, rawFrame, time.Now())
}

func (w *worldSession) useStackableActionAt(p, rawFrame []byte, now time.Time) ([]outboundPacket, error) {
	if w == nil || w.role.ID == 0 || w.loot == nil || w.characters == nil {
		return nil, fmt.Errorf("item action use before character selection")
	}
	r, e := protocol.DecodeUseStackableAction(p)
	if e != nil {
		return nil, e
	}
	if r.ActionType == protocol.PixelFatiguePotionAction {
		return w.usePixelFatiguePotionAt(p, rawFrame, now)
	}
	if r.List != 0 {
		return nil, fmt.Errorf("unsupported action item container %d", r.List)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	key := fmt.Sprintf("consume507/%d/%d/%d/%x", w.role.ID, r.Slot, r.ActionType, sha256.Sum256(rawFrame))

	var usedTemplate uint32
	var remaining uint32
	var expandedSlots uint16
	var didExpand bool
	var expandedAvatarSlots uint16
	var didExpandAvatar bool
	var charSlotStep int
	var repairedAll bool
	var repairedWornRows [][protocol.CurrentItemRecordSize]byte
	var repairedBagEquipRows [][protocol.CurrentItemRecordSize]byte
	if curCap, capErr := w.characters.AccountMaxCharacters(w.account); capErr == nil {
		if bNow, bErr := inventory.ReadBag(w.role.State); bErr == nil {
			for _, it := range bNow.Items {
				if it.Slot == r.Slot && it.Amount > 0 && storage.IsCharacterSlotExpandTemplate(it.Template) {
					if curCap+1 > storage.MaxTotalCharacterSlots {
						return nil, fmt.Errorf("character slots already at maximum")
					}
					break
				}
			}
		}
	}
	saved, applied, e := w.characters.Store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, key, "us100-consume-507-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		b, err := inventory.ReadBag(current.State)
		if err != nil {
			return nil, nil, err
		}
		idx := -1
		for i, it := range b.Items {
			if it.Slot == r.Slot && it.Amount > 0 {
				idx = i
				break
			}
		}
		if idx < 0 {
			return nil, nil, fmt.Errorf("no stackable at slot %d", r.Slot)
		}
		usedTemplate = b.Items[idx].Template
		if isCeraEventBox(usedTemplate) {
			return nil, nil, fmt.Errorf("activity package requires box open")
		}
		// This item requires an activity-state transaction; the stock path
		// would otherwise remove it without restoring any Pixel fatigue.
		if usedTemplate == catalog.PixelFatiguePotionTemplate || usedTemplate == protocol.LotusFinalBoxTemplate || usedTemplate == catalog.SpacetimeFinalReward || catalog.WisdomTicketBox(usedTemplate) {
			return nil, nil, fmt.Errorf("legacy activity reward requires its own action transaction")
		}
		if target, ok := inventoryExpandTarget(usedTemplate); ok || r.ActionType == 0x28 {
			nextSlots, expErr := b.ExpandInventory(target)
			if expErr != nil {
				return nil, nil, expErr
			}
			expandedSlots = nextSlots
			didExpand = true
		}
		if avStep, ok := avatarInventoryExpandStep(usedTemplate); ok {
			nextAvExpanded, expErr := b.ExpandAvatarInventory(avStep)
			if expErr != nil {
				return nil, nil, expErr
			}
			expandedAvatarSlots = nextAvExpanded
			didExpandAvatar = true
		}
		if step, ok := characterSlotExpandStep(usedTemplate); ok {
			charSlotStep = step
		}
		// Explorer Club Shop 3: 10327350 ([add fatigue mileage] 16)
		if usedTemplate == 10327350 {
			var cs character.State
			_ = json.Unmarshal(current.State, &cs)
			// Save fatigue restore marker in receipt; applied after commit via store.
		}
		// Explorer Club Shop 3: 10332975 ([increase status type] [honorExpUp] 10000000)
		var profExpGain uint64
		if usedTemplate == 10332975 {
			profExpGain = 10_000_000
		}
		// Explorer Club Shop 0: 10327301/10327302/10327303 ([any quest clear] slot unlock)
		if usedTemplate == 10327301 || usedTemplate == 10327302 || usedTemplate == 10327303 {
			var cs character.State
			if err := json.Unmarshal(current.State, &cs); err == nil {
				switch usedTemplate {
				case 10327301:
					if cs.Level < 60 {
						return nil, nil, fmt.Errorf("item %d requires level 60+", usedTemplate)
					}
					cs.SlotExpansionMask |= character.SlotExpansionSubEquip // sub-equipment slot
				case 10327302:
					if cs.Level < 65 {
						return nil, nil, fmt.Errorf("item %d requires level 65+", usedTemplate)
					}
					cs.SlotExpansionMask |= character.SlotExpansionMagicStone // magic stone slot
				case 10327303:
					if cs.Level < 90 {
						return nil, nil, fmt.Errorf("item %d requires level 90+", usedTemplate)
					}
					cs.SlotExpansionMask |= character.SlotExpansionEarring // earring slot
				}
				if rawState, merr := mergeRawStateFields(current.State, map[string]any{"slot_expansion_mask": cs.SlotExpansionMask}); merr == nil {
					current.State = rawState
				}
			}
		}
		if usedTemplate == 10327304 {
			var cs character.State
			if err := json.Unmarshal(current.State, &cs); err == nil {
				cs.ExpBuffBonus = max(cs.ExpBuffBonus, 0.10)
				cs.ExpBuffUntil = max(cs.ExpBuffUntil, time.Now().Add(30*time.Minute).Unix())
				if rawState, merr := mergeRawStateFields(current.State, map[string]any{"exp_buff_bonus": cs.ExpBuffBonus, "exp_buff_until": cs.ExpBuffUntil}); merr == nil {
					current.State = rawState
				}
			}
		}
		if profExpGain > 0 {
			var cs character.State
			if err := json.Unmarshal(current.State, &cs); err == nil {
				cs.ProficiencyExp += profExpGain
				if rawState, merr := mergeRawStateFields(current.State, map[string]any{"proficiency_exp": cs.ProficiencyExp}); merr == nil {
					current.State = rawState
				}
			}
		}
		if isFreeRepairCouponTemplate(usedTemplate) {
			repairedAll = false
			cat := loadNPCShopCatalog()
			bagWornCopy := append([]inventory.BagEquipment(nil), b.Worn...)
			for i := range bagWornCopy {
				s := bagWornCopy[i].Slot
				if s <= 26 && (wornRepairSkipMask&(1<<s)) != 0 {
					continue
				}
				maxDur := w.resolveEquipmentMaxDurability(cat, bagWornCopy[i].Template)
				if maxDur > 0 && bagWornCopy[i].Durability < maxDur {
					bagWornCopy[i].Durability = maxDur
					repairedAll = true
				}
			}
			b.Worn = bagWornCopy
			bagEqCopy := append([]inventory.BagEquipment(nil), b.Equipment...)
			for i := range bagEqCopy {
				if bagEqCopy[i].Slot < 3 {
					continue
				}
				maxDur := w.resolveEquipmentMaxDurability(cat, bagEqCopy[i].Template)
				if maxDur > 0 && bagEqCopy[i].Durability < maxDur {
					bagEqCopy[i].Durability = maxDur
					repairedAll = true
				}
			}
			b.Equipment = bagEqCopy
		}
		if b.Items[idx].Amount > 1 {
			b.Items[idx].Amount--
			remaining = b.Items[idx].Amount
		} else {
			b.Items = append(b.Items[:idx], b.Items[idx+1:]...)
			remaining = 0
		}
		updated, err := inventory.SaveBag(current.State, b)
		if err != nil {
			return nil, nil, err
		}
		receipt, err := json.Marshal(map[string]any{"slot": r.Slot, "template": usedTemplate, "action": r.ActionType, "remaining": remaining, "expanded_slots": expandedSlots, "expanded_avatar_slots": expandedAvatarSlots})
		return updated, receipt, err
	})
	if e != nil {
		return nil, e
	}
	if !applied && usedTemplate == 0 {
		if rawRec, recErr := w.characters.Store.CharacterEventReceipt(ctx, w.account, w.role.ID, key); recErr == nil {
			var prior struct {
				Template  uint32 `json:"template"`
				Remaining uint32 `json:"remaining"`
			}
			if json.Unmarshal(rawRec, &prior) == nil {
				usedTemplate = prior.Template
				remaining = prior.Remaining
			}
		}
	}
	saved.WireID = w.role.WireID
	w.role = saved

	b, e := inventory.ReadBag(saved.State)
	if e != nil {
		return nil, e
	}
	row := protocol.EmptySlotItem(r.Slot)
	if remaining > 0 {
		for _, it := range b.Items {
			if it.Slot == r.Slot {
				row = inventory.BagItemRow(it)
				break
			}
		}
	}
	if repairedAll {
		for _, eq := range b.Worn {
			if eq.Slot <= 26 && (wornRepairSkipMask&(1<<eq.Slot)) != 0 {
				continue
			}
			repairedWornRows = append(repairedWornRows, inventory.EquipmentRow(eq))
		}
		sort.Slice(repairedWornRows, func(i, j int) bool {
			return binary.LittleEndian.Uint16(repairedWornRows[i][:]) < binary.LittleEndian.Uint16(repairedWornRows[j][:])
		})
		for _, eq := range b.Equipment {
			if eq.Slot >= 3 {
				repairedBagEquipRows = append(repairedBagEquipRows, inventory.EquipmentRow(eq))
			}
		}
	}
	space0Rows := [][protocol.CurrentItemRecordSize]byte{row}
	if len(repairedBagEquipRows) > 0 {
		space0Rows = append(space0Rows, repairedBagEquipRows...)
		sort.Slice(space0Rows, func(i, j int) bool {
			return binary.LittleEndian.Uint16(space0Rows[i][:]) < binary.LittleEndian.Uint16(space0Rows[j][:])
		})
	}
	update, e := protocol.US224InventoryUpdate(space0Rows)
	if e != nil {
		return nil, e
	}
	var plan []outboundPacket
	// For [add skin storage] (action=170), ACK 507 immediately triggers the
	// client's Skin Storage UI update (0x143a03f60 -> 0x142848ec0), so NOTI
	// 1545 (owned list) and NOTI 1547 (Recently Acquired) MUST precede ACK 507.
	if r.ActionType == actionTypeAddSkinStorage {
		plan = append(plan, w.unlockSkinStorageItem(usedTemplate)...)
	}
	plan = append(plan,
		outboundPacket{"item_action_ack", 1, protocol.CmdUseStackableAction, protocol.UseStackableActionSuccess(r)},
		outboundPacket{"item_action_inventory_updated", 0, 14, update},
	)
	if len(repairedWornRows) > 0 {
		if wUpd, wErr := protocol.US224InventorySpaceUpdate(3, repairedWornRows); wErr == nil {
			plan = append(plan, outboundPacket{"repair_coupon_worn_updated", 0, 14, wUpd})
		}
	}
	if applied && usedTemplate == 10332975 {
		plan = append(plan, w.adventureSyncOverviewAndAchievements(ctx, now)...)
	}
	if applied && (usedTemplate == 10327301 || usedTemplate == 10327302 || usedTemplate == 10327303) {
		plan = append(plan, statusRecalcPacket("slot_unlock_status_recalculated"))
	}
	if didExpand || b.ExpandedSlots > 0 && (r.ActionType == 0x28) {
		slots := expandedSlots
		if slots == 0 {
			slots = b.ExpandedSlots
		}
		if slots > 0 {
			plan = append(plan, outboundPacket{"inventory_expanded", 0, 66, protocol.InventoryExpandNoti(slots)})
		}
	}
	if didExpandAvatar || (b.ExpandedAvatarSlots > 0 && usedTemplate == ceraAvatarExpandTicketTemplate) {
		avNoti := expandedAvatarSlots
		if avNoti == 0 {
			avNoti = b.AvatarNotiExpandedSlots()
		}
		plan = append(plan, outboundPacket{"avatar_inventory_expanded", 0, 66, protocol.AvatarInventoryExpandNoti(avNoti)})
		if avInv, aerr := protocol.US224AvatarRestoreWithEmblems(b.AvatarCapacity(), b.AvatarRows(), b.AvatarEmblemMap()); aerr == nil {
			plan = append(plan, outboundPacket{"avatar_inventory_restored", 0, 13, avInv})
		}
	}
	if kind, days, ok := directContractItem(usedTemplate); ok {
		if applied {
			if err := w.loot.Store.ExtendPremiumContracts(ctx, w.account, map[byte]int64{kind: days}); err != nil {
				return nil, err
			}
		}
		if cpkts, cerr := buildContractRefreshPackets(ctx, w.loot.Store, w.fatigue, w.account, w.role.ID, map[byte]bool{kind: true}); cerr == nil {
			plan = append(plan, cpkts...)
		}
	}
	if vkind, vtarget, ok := vaultUpgradeTarget(usedTemplate); ok && w.vaults != nil {
		if vpkts, verr := applyVaultUpgrade(ctx, w.vaults, w.account, w.role, vkind, vtarget, applied); verr == nil {
			plan = append(plan, vpkts...)
		}
	}
	if charSlotStep > 0 {
		if applied {
			if _, _, expErr := w.characters.Store.ExpandAccountCharacterSlots(ctx, w.account, w.characters.Rules.MaxCharacters, charSlotStep); expErr != nil {
				return nil, expErr
			}
		}
		if totalSlots, capErr := w.characters.AccountMaxCharacters(w.account); capErr == nil {
			plan = append(plan, outboundPacket{"character_slots_expanded", 0, 66, protocol.CharacterSlotExpandNoti(byte(totalSlots))})
		}
	}
	if fpPkts := fatigueRestorePackets(ctx, w.loot.Boosters, w.fatigue, w.account, w.role.ID, usedTemplate, applied, now); len(fpPkts) > 0 {
		plan = append(plan, fpPkts...)
	}
	if ev616Pkts := w.applyEv616Elixir(usedTemplate, applied, now); len(ev616Pkts) > 0 {
		plan = append(plan, ev616Pkts...)
	}
	if dnlPkts := w.applyDNLStackableAction(usedTemplate, applied); len(dnlPkts) > 0 {
		plan = append(plan, dnlPkts...)
	}
	if mcPkts, isMCPiece := w.grantMonsterCollectionStackable(ctx, usedTemplate, applied); isMCPiece && len(mcPkts) > 0 {
		plan = append(plan, mcPkts...)
	}
	if applied {
		plan = append(plan, w.checkTitleBookAfterItemUse(usedTemplate, 1)...)
		plan = append(plan, w.checkTitleBookServerConditions(ctx)...)
	}
	return plan, nil
}

func fatiguePotionAmount(boosters *catalog.BoosterCatalog, tpl uint32) (uint16, bool) {
	if tpl == 10327350 {
		// Explorer Club Shop 3 PVF [add fatigue mileage] 16.
		return 16, true
	}
	if boosters == nil || tpl == 0 || len(boosters.FatiguePotions) == 0 {
		return 0, false
	}
	amt, ok := boosters.FatiguePotions[tpl]
	return amt, ok && amt > 0
}

func fatigueRestorePackets(
	ctx context.Context,
	boosters *catalog.BoosterCatalog,
	fatigue *character.FatigueService,
	account, charID int64,
	usedTemplate uint32,
	applied bool,
	now time.Time,
) []outboundPacket {
	amount, ok := fatiguePotionAmount(boosters, usedTemplate)
	if !ok || fatigue == nil || charID <= 0 {
		return nil
	}
	var (
		fp   storage.FatigueState
		ferr error
	)
	if applied {
		fp, ferr = fatigue.Restore(ctx, account, charID, amount, now)
	} else {
		fp, ferr = fatigue.State(ctx, account, charID, now)
	}
	if ferr != nil {
		return nil
	}
	fpBody, perr := protocol.Fatigue(fp.Used, fp.Limit, fp.UsedMax)
	if perr != nil {
		return nil
	}
	return []outboundPacket{{"fatigue_potion_updated", 0, 36, fpBody}}
}

// redeemStuckCharacterSlotKits automatically redeems any Character Slot Extension
// Kits (2660239 / 590701111) sitting unused in the entering character's bag and
// converts them into unlocked account character slots up to the 100-slot cap.
func redeemStuckCharacterSlotKits(ctx context.Context, characters *character.Service, account int64, role storage.Character) (storage.Character, int, bool, error) {
	if characters == nil || characters.Store == nil || account <= 0 || role.ID <= 0 {
		return role, 0, false, nil
	}
	b, err := inventory.ReadBag(role.State)
	if err != nil {
		return role, 0, false, nil
	}
	curTotal, err := characters.AccountMaxCharacters(account)
	if err != nil {
		return role, 0, false, err
	}
	room := storage.MaxTotalCharacterSlots - curTotal
	if room <= 0 {
		return role, curTotal, false, nil
	}
	type kitConsume struct {
		slot uint16
		tpl  uint32
		take uint32
	}
	var picks []kitConsume
	planned := 0
	for _, it := range b.Items {
		if !storage.IsCharacterSlotExpandTemplate(it.Template) || it.Amount == 0 || planned >= room {
			continue
		}
		take := min(int(it.Amount), room-planned)
		if take > 0 {
			picks = append(picks, kitConsume{slot: it.Slot, tpl: it.Template, take: uint32(take)})
			planned += take
		}
	}
	if planned == 0 {
		return role, curTotal, false, nil
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d/%d/%v", role.ID, curTotal, picks)))
	key := fmt.Sprintf("entry-charslot-redeem/%d/%x", role.ID, sum[:8])
	var redeemedDelta int
	saved, applied, err := characters.Store.CommitCharacterEvent(ctx, account, role.ID, role.ConfigVersion, key, "us100-charslot-bag-redeem-v1", func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
		bagCur, e := inventory.ReadBag(cur.State)
		if e != nil {
			return nil, nil, e
		}
		delta := 0
		for _, pk := range picks {
			for i := range bagCur.Items {
				if bagCur.Items[i].Slot == pk.slot && bagCur.Items[i].Template == pk.tpl && bagCur.Items[i].Amount >= pk.take {
					if bagCur.Items[i].Amount == pk.take {
						bagCur.Items = append(bagCur.Items[:i], bagCur.Items[i+1:]...)
					} else {
						bagCur.Items[i].Amount -= pk.take
					}
					delta += int(pk.take)
					break
				}
			}
		}
		if delta == 0 {
			return nil, nil, fmt.Errorf("no matching character slot kit in bag")
		}
		updated, e := inventory.SaveBag(cur.State, bagCur)
		if e != nil {
			return nil, nil, e
		}
		redeemedDelta = delta
		receipt, e := json.Marshal(map[string]any{"redeemed": delta, "picks": picks})
		return updated, receipt, e
	})
	if err != nil {
		return role, curTotal, false, err
	}
	if !applied {
		total, capErr := characters.AccountMaxCharacters(account)
		return saved, total, false, capErr
	}
	if redeemedDelta <= 0 {
		return saved, curTotal, false, nil
	}
	newTotal, _, err := characters.Store.ExpandAccountCharacterSlots(ctx, account, characters.Rules.MaxCharacters, redeemedDelta)
	if err != nil {
		return role, curTotal, false, err
	}
	saved.WireID = role.WireID
	return saved, newTotal, true, nil
}

// unwrapStuckCeraBoostersOnEntry unwraps deterministic single-reward
// [cera booster] checkout wrappers (e.g. 50020674 -> 50020671, 50020675 -> 50020672,
// 10088433 -> 110) sitting unused in the entering character's bag so they can
// be opened/activated normally by US100 DFO.exe.
func unwrapStuckCeraBoostersOnEntry(ctx context.Context, characters *character.Service, boosters *catalog.BoosterCatalog, account int64, role storage.Character) (storage.Character, int, error) {
	if characters == nil || characters.Store == nil || boosters == nil || account <= 0 || role.ID <= 0 {
		return role, 0, nil
	}
	b, err := inventory.ReadBag(role.State)
	if err != nil {
		return role, 0, nil
	}
	type unwrapSpec struct {
		slot   uint16
		oldTpl uint32
		newTpl uint32
		mult   uint32
	}
	var ops []unwrapSpec
	for _, it := range b.Items {
		if it.Amount == 0 || isCeraEventBox(it.Template) {
			continue
		}
		if _, _, isContract := directContractItem(it.Template); isContract {
			continue
		}
		aw, ok := boosters.UnwrapSingleCeraWrapper(it.Template)
		if !ok || aw.Kind != "" || aw.Template == 0 || aw.Template == it.Template {
			continue
		}
		q := aw.Quantity
		if q == 0 {
			q = 1
		}
		ops = append(ops, unwrapSpec{slot: it.Slot, oldTpl: it.Template, newTpl: aw.Template, mult: q})
	}
	if len(ops) == 0 {
		return role, 0, nil
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d/%v", role.ID, ops)))
	key := fmt.Sprintf("entry-cerabooster-unwrap/%d/%x", role.ID, sum[:8])
	unwrapped := 0
	saved, applied, err := characters.Store.CommitCharacterEvent(ctx, account, role.ID, role.ConfigVersion, key, "us100-cerabooster-entry-unwrap-v1", func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
		bagCur, e := inventory.ReadBag(cur.State)
		if e != nil {
			return nil, nil, e
		}
		count := 0
		for _, op := range ops {
			for i := range bagCur.Items {
				if bagCur.Items[i].Slot == op.slot && bagCur.Items[i].Template == op.oldTpl && bagCur.Items[i].Amount > 0 {
					bagCur.Items[i].Template = op.newTpl
					bagCur.Items[i].Amount *= op.mult
					count++
					break
				}
			}
		}
		if count == 0 {
			return nil, nil, fmt.Errorf("no matching cera booster wrapper in bag")
		}
		updated, e := inventory.SaveBag(cur.State, bagCur)
		if e != nil {
			return nil, nil, e
		}
		unwrapped = count
		receipt, e := json.Marshal(map[string]any{"unwrapped": count, "ops": ops})
		return updated, receipt, e
	})
	if err != nil {
		return role, 0, err
	}
	if !applied {
		return saved, 0, nil
	}
	saved.WireID = role.WireID
	return saved, unwrapped, nil
}

// applyVaultUpgrade persists a Personal Safe I/II or Account Vault upgrade
// and builds the live client notification packet(s):
//   - Safe I:  NOTI 66 subType 1 (u16 1, u16 newSlots)
//   - Safe II: NOTI 66 subType 22 (u16 22, u16 newSlots)
//   - Account: NOTI 13 space 0x0c (u8 0x0c, u16 newSlots, u32 gold, u16 0)
func applyVaultUpgrade(
	ctx context.Context,
	vaults *inventory.VaultService,
	account int64,
	role storage.Character,
	kind byte,
	targetSlots uint16,
	applyMutation bool,
) ([]outboundPacket, error) {
	if vaults == nil {
		return nil, fmt.Errorf("vault service unavailable")
	}
	switch kind {
	case vaultUpgradeSafe1, vaultUpgradeSafe2:
		tab := byte(0)
		if kind == vaultUpgradeSafe2 {
			tab = 1
		}
		var slots uint16
		if applyMutation {
			next, err := vaults.UpgradePersonal(ctx, role, tab, targetSlots)
			if err != nil {
				return nil, err
			}
			slots = next
		} else {
			v, err := vaults.Store.LoadVault(ctx, role.AccountID, role.ID, vaults.Rules.InitialSlots, vaults.Rules.SourceSHA256)
			if err != nil {
				return nil, err
			}
			if tab == 1 {
				slots = v.Slots2
			} else {
				slots = v.Slots
			}
		}
		if slots == 0 {
			return nil, nil
		}
		if tab == 1 {
			return []outboundPacket{{"personal_vault2_upgraded", 0, 66, protocol.PersonalVault2UpgradeNoti(slots)}}, nil
		}
		return []outboundPacket{{"personal_vault_upgraded", 0, 66, protocol.PersonalVaultUpgradeNoti(slots)}}, nil
	case vaultUpgradeAccount:
		var av storage.AccountVaultState
		var err error
		if applyMutation {
			av, err = vaults.UpgradeAccount(ctx, account, targetSlots)
		} else {
			av, err = vaults.Store.LoadAccountVault(ctx, account)
		}
		if err != nil {
			return nil, err
		}
		if av.Slots == 0 {
			return nil, nil
		}
		p, err := vaults.AccountVaultRestorePayload(ctx, account)
		if err != nil {
			return nil, err
		}
		return []outboundPacket{{"account_vault_upgraded", 0, 13, p}}, nil
	}
	return nil, nil
}

// expandInventory answers CMD 422 (0x1a6), sent by DFO_unpacked.exe (0x1439b1136)
// when right-clicking an inventory expansion ticket in the bag.
func (w *worldSession) expandInventory(p, rawFrame []byte) ([]outboundPacket, error) {
	if w == nil || w.role.ID == 0 || w.characters == nil {
		return nil, fmt.Errorf("expand inventory before character selection")
	}
	slot, e := protocol.DecodeExpandInventory(p)
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	key := fmt.Sprintf("expand422/%d/%d/%x", w.role.ID, slot, sha256.Sum256(rawFrame))

	var usedTemplate uint32
	var remaining uint32
	saved, _, e := w.characters.Store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, key, "us100-expand-inventory-422-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		b, err := inventory.ReadBag(current.State)
		if err != nil {
			return nil, nil, err
		}
		idx := -1
		for i, it := range b.Items {
			if it.Slot == slot && it.Amount > 0 {
				idx = i
				break
			}
		}
		if idx < 0 {
			return nil, nil, fmt.Errorf("no expansion ticket at slot %d", slot)
		}
		usedTemplate = b.Items[idx].Template
		target, ok := inventoryExpandTarget(usedTemplate)
		if !ok {
			return nil, nil, fmt.Errorf("template %d is not an inventory expansion ticket", usedTemplate)
		}
		nextSlots, err := b.ExpandInventory(target)
		if err != nil {
			return nil, nil, err
		}
		if b.Items[idx].Amount > 1 {
			b.Items[idx].Amount--
			remaining = b.Items[idx].Amount
		} else {
			b.Items = append(b.Items[:idx], b.Items[idx+1:]...)
			remaining = 0
		}
		updated, err := inventory.SaveBag(current.State, b)
		if err != nil {
			return nil, nil, err
		}
		receipt, err := json.Marshal(map[string]any{"slot": slot, "template": usedTemplate, "remaining": remaining, "expanded_slots": nextSlots})
		return updated, receipt, err
	})
	if e != nil {
		return nil, e
	}
	saved.WireID = w.role.WireID
	w.role = saved

	b, e := inventory.ReadBag(saved.State)
	if e != nil {
		return nil, e
	}
	rows := b.Rows()
	if remaining == 0 {
		rows = append(rows, protocol.EmptySlotItem(slot))
		sort.Slice(rows, func(i, j int) bool {
			return binary.LittleEndian.Uint16(rows[i][:]) < binary.LittleEndian.Uint16(rows[j][:])
		})
	}
	update, e := protocol.US224InventoryUpdate(rows)
	if e != nil {
		return nil, e
	}
	return []outboundPacket{
		{"expand_inventory_bag_updated", 0, 14, update},
		{"inventory_expanded", 0, 66, protocol.InventoryExpandNoti(b.ExpandedSlots)},
	}, nil
}

// levelUpTicketMinMaxSpec returns (levelsGranted, minUsableLevel, maxUsableLevel)
// for US100 [action type] [level up ticket] items (including Explorer Club Shop 0).
func levelUpTicketMinMaxSpec(template uint32) (levels byte, minUsableLevel byte, maxUsableLevel byte) {
	if lv, mn, mx, ok := inventory.LookupLevelUpTicket(template); ok {
		return lv, mn, mx
	}
	switch template {
	case 10327296:
		return 1, 10, 29
	case 10327297:
		return 1, 30, 49
	case 10327298:
		return 1, 50, 69
	case 10327299:
		return 1, 70, 89
	case 10327300:
		return 1, 90, 99
	case 50005863:
		return 3, 1, 83
	case 50005935:
		return 3, 1, 75
	case 10000209:
		return 10, 1, 25
	case 10000211:
		return 10, 1, 35
	case 10000213:
		return 10, 1, 45
	case 10000215:
		return 10, 1, 55
	case 10000217:
		return 10, 1, 65
	case 10099881:
		return 10, 1, 75
	case 10151466, 10327594:
		return 10, 1, 89
	case 10319069, 10334818:
		return 10, 1, 99
	default:
		return 1, 1, 99
	}
}

func levelUpTicketSpec(template uint32) (levels byte, maxUsableLevel byte) {
	lv, _, maxLv := levelUpTicketMinMaxSpec(template)
	return lv, maxLv
}

type levelUpTicketReceipt struct {
	Slot      uint16 `json:"slot"`
	Container byte   `json:"container"`
	Template  uint32 `json:"template"`
	Remaining uint32 `json:"remaining"`
	OldLevel  byte   `json:"old_level"`
	NewLevel  byte   `json:"new_level"`
	ExpGain   uint64 `json:"exp_gain"`
	SPGain    uint16 `json:"sp_gain"`
	TPGain    uint16 `json:"tp_gain"`
}

// useLevelUpTicket answers CMD 410 (0x019a), sent by DFO_unpacked.exe (0x1448b7f40)
// when right-clicking a [level up ticket] stackable in the bag (e.g. 50007821).
func (w *worldSession) useLevelUpTicket(p, rawFrame []byte) ([]outboundPacket, error) {
	if w == nil || w.role.ID == 0 || w.characters == nil || w.progression == nil {
		return nil, fmt.Errorf("level-up ticket requires selected character and progression service")
	}
	r, e := protocol.DecodeLevelUpTicket(p)
	if e != nil {
		return nil, e
	}
	if r.Container != 0 {
		return nil, fmt.Errorf("unsupported level-up ticket container %d", r.Container)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	key := fmt.Sprintf("levelup410/%d/%d/%d/%x", w.role.ID, r.Container, r.Slot, sha256.Sum256(rawFrame))

	var rec levelUpTicketReceipt
	saved, applied, e := w.characters.Store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, key, "us100-levelup-ticket-410-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		b, err := inventory.ReadBag(current.State)
		if err != nil {
			return nil, nil, err
		}
		idx := -1
		for i, it := range b.Items {
			if it.Slot == r.Slot && it.Amount > 0 {
				idx = i
				break
			}
		}
		if idx < 0 {
			return nil, nil, fmt.Errorf("no level-up ticket at slot %d", r.Slot)
		}
		tpl := b.Items[idx].Template
		if isCeraEventBox(tpl) || tpl == catalog.PixelFatiguePotionTemplate || tpl == protocol.LotusFinalBoxTemplate || tpl == catalog.SpacetimeFinalReward || catalog.WisdomTicketBox(tpl) {
			return nil, nil, fmt.Errorf("template %d is not a level-up ticket", tpl)
		}
		var st character.State
		if err := json.Unmarshal(current.State, &st); err != nil {
			return nil, nil, err
		}
		capLv := w.progression.Rules.LevelCap
		if st.Level == 0 || st.Level >= capLv {
			return nil, nil, fmt.Errorf("character level %d already at or above cap %d", st.Level, capLv)
		}
		deltaLv, minUsable, maxUsable := levelUpTicketMinMaxSpec(tpl)
		if minUsable > 0 && st.Level < minUsable {
			return nil, nil, fmt.Errorf("character level %d below ticket min level %d", st.Level, minUsable)
		}
		if maxUsable > 0 && st.Level > maxUsable {
			return nil, nil, fmt.Errorf("character level %d exceeds ticket max level %d", st.Level, maxUsable)
		}
		targetLv := int(st.Level) + int(deltaLv)
		if targetLv > int(capLv) {
			targetLv = int(capLv)
		}
		if targetLv < 2 || targetLv-2 >= len(w.progression.Catalog.Thresholds) {
			return nil, nil, fmt.Errorf("missing experience threshold for target level %d", targetLv)
		}
		targetExp := w.progression.Catalog.Thresholds[targetLv-2]
		var expGain uint64
		if targetExp > st.Experience {
			expGain = targetExp - st.Experience
		}
		var remaining uint32
		if b.Items[idx].Amount > 1 {
			b.Items[idx].Amount--
			remaining = b.Items[idx].Amount
		} else {
			b.Items = append(b.Items[:idx], b.Items[idx+1:]...)
			remaining = 0
		}
		withBag, err := inventory.SaveBag(current.State, b)
		if err != nil {
			return nil, nil, err
		}
		current.State = withBag
		updated, adv, err := w.progression.ApplyGain(current, expGain)
		if err != nil {
			return nil, nil, err
		}
		var tpGain uint16
		for lv := int(st.Level) + 1; lv <= int(adv.Level); lv++ {
			if lv >= 50 && lv <= 100 {
				tpGain++
			}
		}
		spGain := uint16(min(adv.SkillPointGain, 65535))
		rec = levelUpTicketReceipt{
			Slot:      r.Slot,
			Container: r.Container,
			Template:  tpl,
			Remaining: remaining,
			OldLevel:  st.Level,
			NewLevel:  adv.Level,
			ExpGain:   expGain,
			SPGain:    spGain,
			TPGain:    tpGain,
		}
		rawRec, err := json.Marshal(rec)
		return updated.State, rawRec, err
	})
	if e != nil {
		return nil, e
	}
	if !applied {
		var st character.State
		if json.Unmarshal(saved.State, &st) == nil {
			rec.NewLevel = st.Level
		}
	}
	saved.WireID = w.role.WireID
	prevLevel := w.level
	w.role = saved
	expNoti, e := character.ExperiencePayload(saved)
	if e != nil {
		return nil, e
	}
	w.level = expNoti[0]

	b, e := inventory.ReadBag(saved.State)
	if e != nil {
		return nil, e
	}
	rows := b.Rows()
	if rec.Remaining == 0 {
		rows = append(rows, protocol.EmptySlotItem(r.Slot))
		sort.Slice(rows, func(i, j int) bool {
			return binary.LittleEndian.Uint16(rows[i][:]) < binary.LittleEndian.Uint16(rows[j][:])
		})
	}
	update, e := protocol.US224InventoryUpdate(rows)
	if e != nil {
		return nil, e
	}

	plan := []outboundPacket{
		{"levelup_ticket_ack", 1, protocol.CmdUseLevelUpTicket, protocol.LevelUpTicketSuccess(r.Slot, r.Container, rec.ExpGain, rec.SPGain, rec.TPGain)},
		{"levelup_ticket_inventory_updated", 0, 14, update},
		{"levelup_ticket_experience", 0, 37, expNoti},
	}
	plan = w.appendSyncedSkillPackets(plan, saved, "levelup_ticket_skills_updated", "levelup_ticket_pvp_skills_updated")
	if w.quests != nil {
		if availBody, qerr := w.availableQuestPayload(ctx); qerr == nil {
			plan = append(plan, outboundPacket{"levelup_ticket_available_quests", 0, 21, availBody})
		}
	}
	if w.level > prevLevel || rec.NewLevel > rec.OldLevel {
		plan = append(plan, w.onInteractiveEventLevelUp(time.Now())...)
		plan = append(plan, w.checkTitleBookServerConditions(ctx)...)
		if rec.ExpGain > 0 {
			plan = append(plan, w.grantAdventureClubExp(ctx, rec.ExpGain, time.Now())...)
		} else if rec.NewLevel > rec.OldLevel {
			if delta := adventureClubLevelDeltaRawExp(rec.OldLevel, rec.NewLevel); delta > 0 {
				plan = append(plan, w.grantAdventureClubRawExp(ctx, delta, time.Now())...)
			} else {
				plan = append(plan, w.adventureSyncOverviewAndAchievements(ctx, time.Now())...)
			}
		} else {
			plan = append(plan, w.adventureSyncOverviewAndAchievements(ctx, time.Now())...)
		}
	}
	if applied {
		plan = append(plan, w.checkTitleBookAfterItemUse(rec.Template, 1)...)
	}
	return plan, nil
}

type increaseStatusReceipt struct {
	Slot        uint16 `json:"slot"`
	Template    uint32 `json:"template"`
	UsedCount   uint32 `json:"used_count"`
	Remaining   uint32 `json:"remaining"`
	OldLevel    byte   `json:"old_level"`
	NewLevel    byte   `json:"new_level"`
	ExpGain     uint64 `json:"exp_gain"`
	NewTotalExp uint64 `json:"new_total_exp"`
	SPGain      uint16 `json:"sp_gain"`
	TPGain      uint16 `json:"tp_gain"`
}

func lookupStatusIncreaseSpec(boosters *catalog.BoosterCatalog, tpl uint32) (catalog.StatusIncreaseItem, bool) {
	if boosters != nil && len(boosters.StatusItems) > 0 {
		if spec, ok := boosters.StatusItems[tpl]; ok {
			return spec, true
		}
	}
	return catalog.StatusIncreaseItem{}, false
}

func computeStatusExpUnitGain(spec catalog.StatusIncreaseItem, lv byte, curExp uint64, capLv byte, thresholds []uint64) (uint64, bool) {
	if lv == 0 || lv >= capLv || int(lv)-1 >= len(thresholds) {
		return 0, false
	}
	if spec.MinLevel > 0 && lv < spec.MinLevel {
		return 0, false
	}
	if spec.MaxLevel > 0 && lv > spec.MaxLevel {
		return 0, false
	}
	switch spec.Mode {
	case "exp_pct":
		var base uint64
		if lv >= 2 {
			base = thresholds[int(lv)-2]
		}
		next := thresholds[int(lv)-1]
		if next <= base {
			return 0, false
		}
		span := next - base
		gain := (span * spec.Value) / 100
		if gain == 0 && spec.Value > 0 {
			gain = 1
		}
		return gain, true
	case "exp_table":
		for _, r := range spec.Ranges {
			if lv >= r.MinLevel && lv <= r.MaxLevel && r.Value > 0 {
				return r.Value, true
			}
		}
	case "lv_table":
		for _, r := range spec.Ranges {
			if lv >= r.MinLevel && lv <= r.MaxLevel && r.Value > uint64(lv) {
				target := byte(min(r.Value, uint64(capLv)))
				if target <= lv || int(target)-2 >= len(thresholds) {
					return 0, false
				}
				targetExp := thresholds[int(target)-2]
				if targetExp <= curExp {
					return 0, false
				}
				return targetExp - curExp, true
			}
		}
	case "exp_flat":
		if spec.Value > 0 {
			return spec.Value, true
		}
	}
	return 0, false
}

// useIncreaseStatusItem answers CMD 30 (0x1e, CMDPACKET_INCREASE_STATUS), sent when
// right-clicking or Shift+Right-Clicking [increase status type] EXP/level consumables
// (e.g. 50062068 甜美特制经验药瓶 +10% EXP).
func (w *worldSession) useIncreaseStatusItem(p, rawFrame []byte) ([]outboundPacket, error) {
	if w == nil || w.role.ID == 0 || w.characters == nil || w.progression == nil || w.loot == nil {
		return nil, fmt.Errorf("increase status item requires selected character, loot, and progression service")
	}
	r, e := protocol.DecodeIncreaseStatus(p)
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	key := fmt.Sprintf("incstat30/%d/%d/%d/%x", w.role.ID, r.Slot, r.Count, sha256.Sum256(rawFrame))

	var rec increaseStatusReceipt
	saved, applied, e := w.characters.Store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, key, "us100-increase-status-30-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		b, err := inventory.ReadBag(current.State)
		if err != nil {
			return nil, nil, err
		}
		idx := -1
		for i, it := range b.Items {
			if it.Slot == r.Slot && it.Amount > 0 {
				idx = i
				break
			}
		}
		if idx < 0 {
			return nil, nil, fmt.Errorf("no stackable at slot %d", r.Slot)
		}
		tpl := b.Items[idx].Template
		spec, ok := lookupStatusIncreaseSpec(w.loot.Boosters, tpl)
		if !ok {
			return nil, nil, fmt.Errorf("template %d is not a status-increase item", tpl)
		}
		var st character.State
		if err := json.Unmarshal(current.State, &st); err != nil {
			return nil, nil, err
		}
		capLv := w.progression.Rules.LevelCap
		maxUse := min(uint32(r.Count), b.Items[idx].Amount)

		simLv := st.Level
		simExp := st.Experience
		var totalGain uint64
		var usedCount uint32
		for i := uint32(0); i < maxUse; i++ {
			unitGain, ok := computeStatusExpUnitGain(spec, simLv, simExp, capLv, w.progression.Catalog.Thresholds)
			if !ok || unitGain == 0 {
				break
			}
			advStep, aerr := progression.AddExperience(w.progression.Catalog, w.progression.Rules, simLv, simExp, unitGain)
			if aerr != nil {
				break
			}
			simLv, simExp = advStep.Level, advStep.Experience
			totalGain += unitGain
			usedCount++
		}
		if usedCount == 0 {
			return nil, nil, fmt.Errorf("character cannot gain experience from item %d at level %d", tpl, st.Level)
		}

		var remaining uint32
		if b.Items[idx].Amount > usedCount {
			b.Items[idx].Amount -= usedCount
			remaining = b.Items[idx].Amount
		} else {
			b.Items = append(b.Items[:idx], b.Items[idx+1:]...)
			remaining = 0
		}
		withBag, err := inventory.SaveBag(current.State, b)
		if err != nil {
			return nil, nil, err
		}
		current.State = withBag
		updated, adv, err := w.progression.ApplyGain(current, totalGain)
		if err != nil {
			return nil, nil, err
		}
		var tpGain uint16
		for lv := int(st.Level) + 1; lv <= int(adv.Level); lv++ {
			if lv >= 50 && lv <= 100 {
				tpGain++
			}
		}
		spGain := uint16(min(adv.SkillPointGain, 65535))
		rec = increaseStatusReceipt{
			Slot:        r.Slot,
			Template:    tpl,
			UsedCount:   usedCount,
			Remaining:   remaining,
			OldLevel:    st.Level,
			NewLevel:    adv.Level,
			ExpGain:     totalGain,
			NewTotalExp: adv.Experience,
			SPGain:      spGain,
			TPGain:      tpGain,
		}
		rawRec, err := json.Marshal(rec)
		return updated.State, rawRec, err
	})
	if e != nil {
		return nil, e
	}
	if !applied {
		if rawRec, recErr := w.characters.Store.CharacterEventReceipt(ctx, w.account, w.role.ID, key); recErr == nil {
			_ = json.Unmarshal(rawRec, &rec)
		}
	}
	saved.WireID = w.role.WireID
	prevLevel := w.level
	w.role = saved
	expNoti, e := character.ExperiencePayload(saved)
	if e != nil {
		return nil, e
	}
	w.level = expNoti[0]

	b, e := inventory.ReadBag(saved.State)
	if e != nil {
		return nil, e
	}
	rows := b.Rows()
	if rec.Remaining == 0 {
		rows = append(rows, protocol.EmptySlotItem(r.Slot))
		sort.Slice(rows, func(i, j int) bool {
			return binary.LittleEndian.Uint16(rows[i][:]) < binary.LittleEndian.Uint16(rows[j][:])
		})
	}
	update, e := protocol.US224InventoryUpdate(rows)
	if e != nil {
		return nil, e
	}

	ackExpGain := uint32(min(rec.ExpGain, uint64(math.MaxUint32)))
	plan := []outboundPacket{
		{"increase_status_ack", 1, protocol.CmdUseIncreaseStatus, protocol.IncreaseStatusExpSuccess(r.Slot, ackExpGain, rec.SPGain, rec.TPGain, uint32(rec.NewLevel), rec.NewTotalExp)},
		{"increase_status_inventory_updated", 0, 14, update},
		{"increase_status_experience", 0, 37, expNoti},
	}
	if w.level > prevLevel || rec.NewLevel > rec.OldLevel {
		plan = w.appendSyncedSkillPackets(plan, saved, "increase_status_skills_updated", "increase_status_pvp_skills_updated")
		if w.quests != nil {
			if availBody, qerr := w.availableQuestPayload(ctx); qerr == nil {
				plan = append(plan, outboundPacket{"increase_status_available_quests", 0, 21, availBody})
			}
		}
		plan = append(plan, w.onInteractiveEventLevelUp(time.Now())...)
		plan = append(plan, w.checkTitleBookServerConditions(ctx)...)
	}
	if rec.ExpGain > 0 {
		plan = append(plan, w.grantAdventureClubExp(ctx, rec.ExpGain, time.Now())...)
	}
	if applied && rec.UsedCount > 0 {
		useCount := uint16(min(rec.UsedCount, uint32(math.MaxUint16)))
		plan = append(plan, w.checkTitleBookAfterItemUse(rec.Template, useCount)...)
	}
	return plan, nil
}
