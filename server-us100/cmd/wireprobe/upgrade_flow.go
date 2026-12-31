package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"sort"
	"time"
)

const (
	clearCubeFragmentID    uint32 = inventory.ClearCubeFragmentID // 3037 (Account Cube slot 367)
	crystallizedChaosID    uint32 = 3242                          // Normal Amplify material
	intenseEnergyID        uint32 = 3326                          // Refining Furnace material
	ryanCoreID             uint32 = 10327281                      // Safe Reinforce material
	harmoniousCrystalID    uint32 = 10327282                      // Safe Amplify material
	ancientWisdomRemainsID uint32 = 10313659                      // Equipment Modification material & break bonus
)

type safeUpgradeStep struct {
	failRate  int // per 100,000
	failBonus int // per 100,000
	qty       uint32
	goldCost  uint32
}

// Verified from US100 PVF etc/upgrade.etc [safe upgrade] (levels 0..11).
var safeReinforceTable = [12]safeUpgradeStep{
	0:  {failRate: 0, failBonus: 0, qty: 29, goldCost: 180360},
	1:  {failRate: 0, failBonus: 0, qty: 30, goldCost: 180360},
	2:  {failRate: 0, failBonus: 0, qty: 31, goldCost: 180360},
	3:  {failRate: 0, failBonus: 0, qty: 32, goldCost: 180360},
	4:  {failRate: 20000, failBonus: 5000, qty: 59, goldCost: 359265},
	5:  {failRate: 30000, failBonus: 5000, qty: 66, goldCost: 400300},
	6:  {failRate: 40000, failBonus: 5000, qty: 72, goldCost: 432948},
	7:  {failRate: 50000, failBonus: 5000, qty: 80, goldCost: 481989},
	8:  {failRate: 60000, failBonus: 5000, qty: 90, goldCost: 546593},
	9:  {failRate: 70000, failBonus: 5000, qty: 105, goldCost: 633275},
	10: {failRate: 92000, failBonus: 2000, qty: 356, goldCost: 2153040},
	11: {failRate: 97000, failBonus: 1000, qty: 1108, goldCost: 6704400},
}

type safeAmplifyStep struct {
	failRate  int // per 100,000
	failBonus int // per 100,000
	weaponQty uint32
	weaponGP  uint32
	armorQty  uint32
	armorGP   uint32
}

// Verified from US100 PVF etc/amplifyupgrade.etc [safe upgrade] (levels 0..9).
var safeAmplifyTable = [10]safeAmplifyStep{
	0: {failRate: 0, failBonus: 0, weaponQty: 36, weaponGP: 430100, armorQty: 16, armorGP: 189860},
	1: {failRate: 0, failBonus: 0, weaponQty: 41, weaponGP: 490600, armorQty: 21, armorGP: 250360},
	2: {failRate: 0, failBonus: 0, weaponQty: 46, weaponGP: 551100, armorQty: 26, armorGP: 310860},
	3: {failRate: 0, failBonus: 0, weaponQty: 51, weaponGP: 611600, armorQty: 31, armorGP: 371360},
	4: {failRate: 30000, failBonus: 10000, weaponQty: 55, weaponGP: 876652, armorQty: 46, armorGP: 490750},
	5: {failRate: 40000, failBonus: 10000, weaponQty: 67, weaponGP: 1072098, armorQty: 58, armorGP: 615450},
	6: {failRate: 50000, failBonus: 10000, weaponQty: 109, weaponGP: 1730400, armorQty: 98, armorGP: 1043132},
	7: {failRate: 50000, failBonus: 5000, weaponQty: 122, weaponGP: 1932679, armorQty: 109, armorGP: 1157283},
	8: {failRate: 60000, failBonus: 5000, weaponQty: 230, weaponGP: 3656400, armorQty: 212, armorGP: 2246200},
	9: {failRate: 70000, failBonus: 5000, weaponQty: 320, weaponGP: 5084870, armorQty: 277, armorGP: 2937440},
}

// Verified from US100 PVF etc/upgrade.etc [cost] (levels 0..101).
var normalUpgradeBaseCost = [102]uint32{
	0, 120, 160, 220, 260, 320, 360, 400, 460, 520,
	600, 680, 760, 840, 920, 1000, 1100, 1180, 1260, 1340,
	1440, 1540, 1640, 1720, 1820, 1920, 2020, 2120, 2200, 2300,
	3000, 3150, 3300, 3450, 3600, 3750, 3900, 4050, 4200, 4350,
	4500, 4725, 4950, 5175, 5400, 5625, 5850, 6075, 6300, 6525,
	8525, 8840, 9155, 9470, 9785, 10100, 10415, 10730, 11045, 13545,
	13905, 14265, 18405, 18855, 19305, 25805, 26435, 27065, 27695, 28325,
	34825, 35455, 36085, 36715, 37345, 37975, 38605, 39235, 39865, 40495,
	46995, 47835, 48675, 49515, 50355, 51195, 52035, 52875, 53715, 54555,
	55395, 57075, 58755, 60435, 62115, 63795, 65475, 67155, 68835, 70515,
	72195, 73875,
}

// Verified from US100 PVF etc/amplifyupgrade.etc [cost] (levels 0..101).
var normalAmplifyBaseCost = [102]uint32{
	0, 600, 800, 1100, 1300, 1600, 1800, 2000, 2300, 2600,
	3000, 3400, 3800, 4200, 4600, 5000, 5500, 5900, 6300, 6700,
	7200, 7700, 8200, 8600, 9100, 9600, 10100, 10600, 11000, 11500,
	12000, 12600, 13200, 13800, 14400, 15000, 15600, 16200, 16800, 17400,
	18000, 18900, 19800, 20700, 21600, 22500, 23400, 24300, 25200, 26100,
	27000, 27900, 28800, 29700, 30600, 31500, 32400, 33300, 34200, 35100,
	36000, 36900, 37800, 38700, 39600, 40500, 41400, 42300, 43200, 44100,
	45000, 45900, 46800, 47700, 48600, 49500, 50400, 51300, 52200, 53100,
	54000, 55200, 56400, 57600, 58800, 60000, 61200, 62400, 63600, 64800,
	66000, 68400, 70800, 73200, 75600, 78000, 80400, 82800, 85200, 87600,
	90000, 92400,
}

func secureRandInt(n int) int {
	if n <= 1 {
		return 0
	}
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		return 0
	}
	return int(v.Int64())
}

func equipmentMeta(wear *inventory.WearService, tpl uint32) (minLevel, rarity int32) {
	if wear != nil && wear.Catalog != nil {
		if ml, rr, ok := wear.Catalog.Meta(tpl); ok {
			return ml, rr
		}
	}
	return 100, 4
}

func isUpgradeWeapon(wear *inventory.WearService, space byte, slot uint16, tpl uint32) bool {
	if space == 3 {
		return slot == 12
	}
	if wear != nil && wear.Catalog != nil && wear.Catalog.Has(tpl) {
		return wear.Catalog.IsWeapon(tpl)
	}
	return true
}

func npcUpgradeSuccessRate(currentLevel byte) int {
	switch {
	case currentLevel <= 3:
		return 100
	case currentLevel == 4:
		return 80
	case currentLevel == 5:
		return 70
	case currentLevel == 6:
		return 60
	case currentLevel == 7:
		return 50
	case currentLevel == 8:
		return 40
	case currentLevel == 9:
		return 35
	case currentLevel == 10:
		return 30
	case currentLevel == 11:
		return 25
	default:
		return 20
	}
}

func rarityAt(weights [8]float64, rarity int32) float64 {
	if rarity < 0 {
		return weights[0]
	}
	if int(rarity) >= len(weights) {
		return weights[len(weights)-1]
	}
	return weights[rarity]
}

func normalReinforceGoldCost(minLevel, rarity int32, currentLevel byte, isWeapon bool, space byte) uint32 {
	if minLevel < 0 {
		minLevel = 0
	}
	base := float64(normalUpgradeBaseCost[101])
	if int(minLevel) < len(normalUpgradeBaseCost) && minLevel < 96 {
		base = float64(normalUpgradeBaseCost[minLevel])
	}
	if space == protocol.InsigniaSpace {
		flagRarity := [8]float64{1.0, 2.20, 5.50, 10.50, 20.0, 15.0, 18.40, 20.0}
		v := math.Round(base * rarityAt(flagRarity, rarity) * upgradeLevelCostWeight(currentLevel))
		if v < 0 {
			return 0
		}
		return uint32(v)
	}
	rWeights := [8]float64{0.50, 1.50, 3.0, 5.0, 8.0, 4.0, 6.0, 8.0}
	if minLevel >= 96 {
		rWeights = [8]float64{0.50, 1.50, 3.0, 8.0, 8.0, 4.0, 8.0, 8.0}
	}
	typeMult := 1.0
	if isWeapon {
		typeMult = 1.20
	}
	v := math.Round(base * rarityAt(rWeights, rarity) * typeMult * upgradeLevelCostWeight(currentLevel))
	if v < 0 {
		return 0
	}
	return uint32(v)
}

func upgradeLevelCostWeight(lv byte) float64 {
	switch {
	case lv <= 3:
		return 0.50
	case lv == 4:
		return 1.00
	case lv == 5:
		return 1.10
	case lv == 6:
		return 1.20
	case lv == 7:
		return 1.30
	case lv == 8:
		return 1.40
	case lv <= 10:
		return 1.50
	case lv == 11:
		return 2.50
	case lv == 12:
		return 4.00
	case lv == 13:
		return 6.00
	case lv == 14:
		return 8.50
	case lv == 15:
		return 11.50
	case lv == 16:
		return 15.00
	default:
		return 16.00
	}
}

func normalAmplifyGoldCost(minLevel, rarity int32, isWeapon bool) uint32 {
	if minLevel < 0 {
		minLevel = 0
	}
	base := float64(normalAmplifyBaseCost[101])
	if int(minLevel) < len(normalAmplifyBaseCost) && minLevel < 96 {
		base = float64(normalAmplifyBaseCost[minLevel])
	}
	rWeights := [8]float64{0.25, 0.75, 1.50, 2.50, 4.0, 2.0, 3.0, 4.0}
	if minLevel >= 96 {
		rWeights = [8]float64{0.25, 0.75, 1.50, 4.0, 4.0, 2.0, 4.0, 4.0}
	}
	typeMult := 0.70
	if isWeapon {
		typeMult = 2.00
	}
	v := math.Round(base * rarityAt(rWeights, rarity) * typeMult)
	if v < 0 {
		return 0
	}
	return uint32(v)
}

func consumeBagItemOne(items []inventory.BagItem, slot uint16, expectedTpl uint32) ([]inventory.BagItem, uint32, uint32, error) {
	idx := -1
	for i, it := range items {
		if it.Slot == slot && it.Amount > 0 {
			idx = i
			break
		}
	}
	if idx < 0 {
		return items, 0, 0, fmt.Errorf("no stackable at slot %d", slot)
	}
	if expectedTpl != 0 && items[idx].Template != expectedTpl {
		return items, 0, 0, fmt.Errorf("slot %d template %d does not match %d", slot, items[idx].Template, expectedTpl)
	}
	tpl := items[idx].Template
	out := append([]inventory.BagItem(nil), items...)
	var remaining uint32
	if out[idx].Amount > 1 {
		out[idx].Amount--
		remaining = out[idx].Amount
	} else {
		out = append(out[:idx], out[idx+1:]...)
		remaining = 0
	}
	return out, tpl, remaining, nil
}

func consumeBagTemplatePreferSlot(items []inventory.BagItem, preferredSlot uint16, tpl, need uint32) (after []inventory.BagItem, usedSlot uint16, slotRem uint32, emptied []uint16, err error) {
	if need == 0 {
		return items, preferredSlot, 0, nil, nil
	}
	if preferredSlot != 0xffff {
		for _, it := range items {
			if it.Slot == preferredSlot && it.Amount > 0 && it.Template == tpl {
				if it.Amount >= need {
					after, _, rem, cerr := consumeBagItemQty(items, preferredSlot, tpl, need)
					if cerr != nil {
						return items, preferredSlot, 0, nil, cerr
					}
					var emp []uint16
					if rem == 0 {
						emp = append(emp, preferredSlot)
					}
					return after, preferredSlot, rem, emp, nil
				}
				break
			}
		}
	}
	firstSlot := uint16(0xffff)
	if preferredSlot != 0xffff {
		firstSlot = preferredSlot
	}
	for _, it := range items {
		if it.Template == tpl && it.Amount > 0 && (firstSlot == 0xffff || it.Slot < firstSlot) {
			firstSlot = it.Slot
		}
	}
	after, emp, cerr := consumeBagTemplateCount(items, tpl, need)
	if cerr != nil {
		return items, firstSlot, 0, nil, cerr
	}
	for _, it := range after {
		if it.Slot == firstSlot {
			slotRem = it.Amount
			break
		}
	}
	return after, firstSlot, slotRem, emp, nil
}

func findBagItemAtSlot(items []inventory.BagItem, slot uint16) (inventory.BagItem, bool) {
	for _, it := range items {
		if it.Slot == slot && it.Amount > 0 {
			return it, true
		}
	}
	return inventory.BagItem{}, false
}

func findEquipmentIndex(list []inventory.BagEquipment, slot uint16, tpl uint32) int {
	for i, eq := range list {
		if eq.Slot == slot && (tpl == 0 || eq.Template == tpl) {
			return i
		}
	}
	return -1
}

func equipmentTemplateAt(state json.RawMessage, space byte, slot uint16) uint32 {
	b, err := inventory.ReadBag(state)
	if err != nil {
		return 0
	}
	var list []inventory.BagEquipment
	switch space {
	case 0:
		list = b.Equipment
	case 3:
		list = b.Worn
	case protocol.InsigniaSpace:
		list = b.Insignias
	}
	if idx := findEquipmentIndex(list, slot, 0); idx >= 0 {
		return list[idx].Template
	}
	return 0
}

// handleUpgradeItem answers US v2.24 CMD 80 (ENUM_CMDPACKET_UPGRADE_ITEM) for:
//   - Safe Reinforce (mode=0, extra_flag=1, 10327281 + Gold)
//   - Safe Amplify (mode=1, extra_flag=1, 10327282 + Gold)
//   - Reinforcement / Amplification Tickets ([equipment (amplify) reinforcement ticket])
//   - Account Cube (slot 367 = Clear Cube 3037 + Gold) & Bag Material (3037 / 3242)
//   - Portable Reinforcer / Portable Amplifier (bag consumable, 0 Gold)
//   - Pure NPC Kiri/Klonter (+1) & Guild Insignia (space 0x25)
func handleUpgradeItem(
	ctx context.Context,
	store *storage.Store,
	wear *inventory.WearService,
	tickets *catalog.TicketCatalog,
	account int64,
	role storage.Character,
	rawFrame, plaintext []byte,
	rng func(int) int,
) (storage.Character, []outboundPacket, protocol.UpgradeItemResult, error) {
	var res protocol.UpgradeItemResult
	if store == nil || role.ID == 0 {
		return role, nil, res, fmt.Errorf("upgrade requires owned character")
	}
	req, err := protocol.DecodeUpgradeItem(plaintext)
	if err != nil {
		return role, nil, res, err
	}
	if rng == nil {
		rng = secureRandInt
	}
	key := fmt.Sprintf("upgrade80/%d/%d/%d/%d/%x", role.ID, req.Mode, req.TargetSpace, req.TargetSlot, sha256.Sum256(rawFrame))

	var consumedTicketSlot uint16 = 0xffff
	var ticketRemaining uint32
	var consumedProtectSlot uint16 = 0xffff
	var consumedAuxSlot uint16 = 0xffff
	var auxRemaining uint32
	var emptied []uint16
	touchedAcct := map[uint16]uint32{}
	var updatedEquip inventory.BagEquipment
	var bagAfter inventory.Bag

	saved, _, applied, err := store.CommitCharacterEventWithMaterialDeltas(ctx, account, role.ID, role.ConfigVersion, key, "us100-upgrade-80-v1", func(current storage.Character, acctMats map[uint32]uint32) (json.RawMessage, json.RawMessage, map[uint32]int64, error) {
		consumedTicketSlot = 0xffff
		ticketRemaining = 0
		consumedProtectSlot = 0xffff
		consumedAuxSlot = 0xffff
		auxRemaining = 0
		emptied = nil
		touchedAcct = map[uint16]uint32{}
		matDeltas := map[uint32]int64{}

		b, e := inventory.ReadBag(current.State)
		if e != nil {
			return nil, nil, nil, e
		}
		var targetList []inventory.BagEquipment
		switch req.TargetSpace {
		case 0:
			targetList = append([]inventory.BagEquipment(nil), b.Equipment...)
		case 3:
			targetList = append([]inventory.BagEquipment(nil), b.Worn...)
		case protocol.InsigniaSpace:
			targetList = append([]inventory.BagEquipment(nil), b.Insignias...)
		}
		eqIdx := findEquipmentIndex(targetList, req.TargetSlot, req.TargetTemplate)
		if eqIdx < 0 {
			return nil, nil, nil, fmt.Errorf("equipment %d not found at space %d slot %d", req.TargetTemplate, req.TargetSpace, req.TargetSlot)
		}
		eq := targetList[eqIdx]
		if req.Mode == 1 && (eq.AmplifyType == 0 || eq.AmplifyType == 0x80) {
			return nil, nil, nil, fmt.Errorf("equipment at slot %d is not purified for amplification", req.TargetSlot)
		}
		if req.Mode == 0 && eq.AmplifyType != 0 {
			return nil, nil, nil, fmt.Errorf("equipment at slot %d is amplified and cannot use normal reinforcement", req.TargetSlot)
		}

		oldLevel := eq.EffectiveUpgrade()
		newLevel := oldLevel
		var outcome byte = 1
		var useTicketType byte = 0
		minLv, rarity := equipmentMeta(wear, eq.Template)
		isWeapon := isUpgradeWeapon(wear, req.TargetSpace, req.TargetSlot, eq.Template)

		// Helper for normal +1 attempt (supports ExtraSlot2 booster, ProtectSlot, and downgrade thresholds).
		runNormalAttempt := func(allowProtect bool) {
			if oldLevel >= 31 {
				return
			}
			rate := npcUpgradeSuccessRate(oldLevel)
			if req.ExtraSlot2 != 0xffff {
				if _, ok := findBagItemAtSlot(b.Items, req.ExtraSlot2); ok {
					if itemsAfter, _, auxRem, ae := consumeBagItemOne(b.Items, req.ExtraSlot2, 0); ae == nil {
						b.Items = itemsAfter
						consumedAuxSlot = req.ExtraSlot2
						auxRemaining = auxRem
						if auxRem == 0 {
							emptied = append(emptied, req.ExtraSlot2)
						}
						rate += 5
						if rate > 100 {
							rate = 100
						}
					}
				}
			}
			if rng(100) < rate {
				outcome = 0
				newLevel = oldLevel + 1
				eq.SafeUpgradeBonus = 0
				return
			}
			downgradeThreshold := byte(10)
			if req.Mode == 1 {
				downgradeThreshold = 4
			}
			if oldLevel < downgradeThreshold {
				outcome = 1
				newLevel = oldLevel
				return
			}
			if allowProtect && req.ProtectSlot != 0xffff {
				if itemsAfter, _, protRem, pe := consumeBagItemOne(b.Items, req.ProtectSlot, 0); pe == nil {
					b.Items = itemsAfter
					consumedProtectSlot = req.ProtectSlot
					if protRem == 0 {
						emptied = append(emptied, req.ProtectSlot)
					}
					outcome = 1
					newLevel = oldLevel
					return
				}
			}
			outcome = 2
			newLevel = oldLevel - 1
			eq.SafeUpgradeBonus = 0
		}

		// Path 1: Safe Reinforce (Mode=0, ExtraFlag=1)
		if req.Mode == 0 && req.ExtraFlag == 1 {
			if int(oldLevel) >= len(safeReinforceTable) {
				return nil, nil, nil, fmt.Errorf("safe reinforce max level is +%d (current +%d)", len(safeReinforceTable)-1, oldLevel)
			}
			step := safeReinforceTable[oldLevel]
			if b.Gold < step.goldCost {
				return nil, nil, nil, fmt.Errorf("insufficient gold for safe reinforce: have %d need %d", b.Gold, step.goldCost)
			}
			itemsAfter, usedSlot, slotRem, emp, ce := consumeBagTemplatePreferSlot(b.Items, req.TicketSlot, ryanCoreID, step.qty)
			if ce != nil {
				return nil, nil, nil, ce
			}
			b.Items = itemsAfter
			b.Gold -= step.goldCost
			emptied = append(emptied, emp...)
			consumedTicketSlot = usedSlot
			ticketRemaining = slotRem
			useTicketType = 0

			succRate := (100000 - step.failRate) + int(eq.SafeUpgradeBonus)
			if succRate < 1 {
				succRate = 1
			}
			if succRate > 100000 {
				succRate = 100000
			}
			if rng(100000) < succRate {
				outcome = 0
				newLevel = oldLevel + 1
				eq.SafeUpgradeBonus = 0
			} else {
				outcome = 1
				newLevel = oldLevel
				bonus := eq.SafeUpgradeBonus + uint32(step.failBonus)
				if bonus > 100000 {
					bonus = 100000
				}
				eq.SafeUpgradeBonus = bonus
			}
		} else if req.Mode == 1 && req.ExtraFlag == 1 {
			// Path 2: Safe Amplify (Mode=1, ExtraFlag=1)
			if int(oldLevel) >= len(safeAmplifyTable) {
				return nil, nil, nil, fmt.Errorf("safe amplify max level is +%d (current +%d)", len(safeAmplifyTable)-1, oldLevel)
			}
			step := safeAmplifyTable[oldLevel]
			qty, goldCost := step.armorQty, step.armorGP
			if isWeapon {
				qty, goldCost = step.weaponQty, step.weaponGP
			}
			if b.Gold < goldCost {
				return nil, nil, nil, fmt.Errorf("insufficient gold for safe amplify: have %d need %d", b.Gold, goldCost)
			}
			itemsAfter, usedSlot, slotRem, emp, ce := consumeBagTemplatePreferSlot(b.Items, req.TicketSlot, harmoniousCrystalID, qty)
			if ce != nil {
				return nil, nil, nil, ce
			}
			b.Items = itemsAfter
			b.Gold -= goldCost
			emptied = append(emptied, emp...)
			consumedTicketSlot = usedSlot
			ticketRemaining = slotRem
			useTicketType = 0

			succRate := (100000 - step.failRate) + int(eq.SafeUpgradeBonus)
			if succRate < 1 {
				succRate = 1
			}
			if succRate > 100000 {
				succRate = 100000
			}
			if rng(100000) < succRate {
				outcome = 0
				newLevel = oldLevel + 1
				eq.SafeUpgradeBonus = 0
			} else {
				outcome = 1
				newLevel = oldLevel
				bonus := eq.SafeUpgradeBonus + uint32(step.failBonus)
				if bonus > 100000 {
					bonus = 100000
				}
				eq.SafeUpgradeBonus = bonus
			}
		} else if cubeSlot, hasCube := inventory.AccountCubeSoulSlot(clearCubeFragmentID); hasCube && req.TicketSlot == cubeSlot {
			// Path 4: Account Cube Warehouse Clear Cube (slot 367) + Gold
			if req.Mode != 0 && req.TargetSpace != protocol.InsigniaSpace {
				return nil, nil, nil, fmt.Errorf("clear cubes cannot be used in amplify mode")
			}
			if oldLevel >= 31 {
				return nil, nil, nil, fmt.Errorf("equipment already at max level +%d", oldLevel)
			}
			cubeCost := uint32(10 * (int(oldLevel) + 1))
			goldCost := normalReinforceGoldCost(minLv, rarity, oldLevel, isWeapon, req.TargetSpace)
			if b.Gold < goldCost {
				return nil, nil, nil, fmt.Errorf("insufficient gold for reinforce: have %d need %d", b.Gold, goldCost)
			}
			haveCube := acctMats[clearCubeFragmentID]
			if haveCube < cubeCost {
				return nil, nil, nil, fmt.Errorf("insufficient clear cubes: have %d need %d", haveCube, cubeCost)
			}
			matDeltas[clearCubeFragmentID] = -int64(cubeCost)
			remCube := haveCube - cubeCost
			touchedAcct[cubeSlot] = remCube
			b.Gold -= goldCost
			consumedTicketSlot = cubeSlot
			ticketRemaining = remCube
			useTicketType = 0
			runNormalAttempt(true)
		} else if req.TicketSlot != 0xffff {
			// Inspect ordinary bag slot: ticket vs bag material (3037/3242) vs portable reinforcer/amplifier.
			slotItem, found := findBagItemAtSlot(b.Items, req.TicketSlot)
			if !found {
				return nil, nil, nil, fmt.Errorf("no stackable at slot %d", req.TicketSlot)
			}
			if tickets != nil {
				if tdef, ok := tickets.Tickets[slotItem.Template]; ok && (tdef.Kind == "reinforce" || tdef.Kind == "amplify") {
					// Path 3: Reinforcement Ticket / Amplification Ticket
					if req.Mode == 1 && tdef.Kind != "amplify" {
						return nil, nil, nil, fmt.Errorf("ticket %d (kind %s) cannot be used for amplification", slotItem.Template, tdef.Kind)
					}
					if req.Mode == 0 && tdef.Kind != "reinforce" {
						return nil, nil, nil, fmt.Errorf("ticket %d (kind %s) cannot be used for reinforcement", slotItem.Template, tdef.Kind)
					}
					targetLv := int(tdef.Level)
					if tdef.Mode == "increase" {
						targetLv = int(oldLevel) + int(tdef.Level)
						if tdef.MaxLevel >= 0 && targetLv > tdef.MaxLevel {
							targetLv = tdef.MaxLevel
						}
					}
					if targetLv < 1 {
						targetLv = 1
					}
					if targetLv > 15 {
						targetLv = 15
					}
					if tdef.Mode == "fixed" && int(oldLevel) >= targetLv {
						return nil, nil, nil, fmt.Errorf("equipment +%d already at or above ticket level +%d", oldLevel, targetLv)
					}
					itemsAfter, _, rem, ce := consumeBagItemOne(b.Items, req.TicketSlot, slotItem.Template)
					if ce != nil {
						return nil, nil, nil, ce
					}
					b.Items = itemsAfter
					if rem == 0 {
						emptied = append(emptied, req.TicketSlot)
					}
					consumedTicketSlot = req.TicketSlot
					ticketRemaining = rem
					useTicketType = 1

					rate := int(tdef.Rate)
					if rate < 1 {
						rate = 1
					}
					if rate > 100 {
						rate = 100
					}
					if rng(100) < rate {
						outcome = 0
						newLevel = byte(targetLv)
						eq.SafeUpgradeBonus = 0
					} else {
						outcome = 1
						newLevel = oldLevel
					}
					goto applyUpgradeResult
				}
			}

			// Path 5a: Ordinary bag Clear Cubes (3037) or Crystallized Chaos (3242) + Gold
			if oldLevel >= 31 {
				return nil, nil, nil, fmt.Errorf("equipment already at max level +%d", oldLevel)
			}
			if req.Mode == 0 && slotItem.Template == clearCubeFragmentID {
				cubeCost := uint32(10 * (int(oldLevel) + 1))
				goldCost := normalReinforceGoldCost(minLv, rarity, oldLevel, isWeapon, req.TargetSpace)
				if b.Gold < goldCost {
					return nil, nil, nil, fmt.Errorf("insufficient gold for reinforce: have %d need %d", b.Gold, goldCost)
				}
				itemsAfter, usedSlot, slotRem, emp, ce := consumeBagTemplatePreferSlot(b.Items, req.TicketSlot, clearCubeFragmentID, cubeCost)
				if ce != nil {
					return nil, nil, nil, ce
				}
				b.Items = itemsAfter
				b.Gold -= goldCost
				emptied = append(emptied, emp...)
				consumedTicketSlot = usedSlot
				ticketRemaining = slotRem
				useTicketType = 0
				runNormalAttempt(true)
			} else if req.Mode == 1 && slotItem.Template == crystallizedChaosID {
				chaosCost := uint32(int(oldLevel) + 1)
				goldCost := normalAmplifyGoldCost(minLv, rarity, isWeapon)
				if b.Gold < goldCost {
					return nil, nil, nil, fmt.Errorf("insufficient gold for amplify: have %d need %d", b.Gold, goldCost)
				}
				itemsAfter, usedSlot, slotRem, emp, ce := consumeBagTemplatePreferSlot(b.Items, req.TicketSlot, crystallizedChaosID, chaosCost)
				if ce != nil {
					return nil, nil, nil, ce
				}
				b.Items = itemsAfter
				b.Gold -= goldCost
				emptied = append(emptied, emp...)
				consumedTicketSlot = usedSlot
				ticketRemaining = slotRem
				useTicketType = 0
				runNormalAttempt(true)
			} else {
				// Path 5b: Portable Reinforcer / Portable Amplifier bag consumable (1 charge, 0 gold)
				itemsAfter, _, rem, ce := consumeBagItemOne(b.Items, req.TicketSlot, slotItem.Template)
				if ce != nil {
					return nil, nil, nil, ce
				}
				b.Items = itemsAfter
				if rem == 0 {
					emptied = append(emptied, req.TicketSlot)
				}
				consumedTicketSlot = req.TicketSlot
				ticketRemaining = rem
				useTicketType = 0
				runNormalAttempt(true)
			}
		} else {
			// Path 5c: Pure NPC / event Kiri or Klonter without material slot (ticket_slot == 0xffff)
			if oldLevel >= 31 {
				return nil, nil, nil, fmt.Errorf("equipment already at max level +%d", oldLevel)
			}
			useTicketType = 0
			runNormalAttempt(true)
		}

	applyUpgradeResult:
		eq.Upgrade = newLevel
		if req.Mode == 1 {
			eq.AmplifyValue = tickets.ComputeAmplifyValue(minLv, rarity, newLevel)
		}
		targetList[eqIdx] = eq
		switch req.TargetSpace {
		case 0:
			b.Equipment = targetList
		case 3:
			b.Worn = targetList
		case protocol.InsigniaSpace:
			b.Insignias = targetList
		}
		updatedEquip = eq
		bagAfter = b

		res = protocol.UpgradeItemResult{
			Mode:            req.Mode,
			TicketSlot:      consumedTicketSlot,
			TicketRemaining: ticketRemaining,
			ProtectSlot:     consumedProtectSlot,
			UseTicketType:   useTicketType,
			OldLevel:        oldLevel,
			Outcome:         outcome,
			NewLevel:        newLevel,
			TargetSpace:     req.TargetSpace,
			TargetSlot:      req.TargetSlot,
			AuxSlot:         consumedAuxSlot,
			AuxRemaining:    auxRemaining,
		}

		updated, e := inventory.SaveBag(current.State, b)
		if e != nil {
			return nil, nil, nil, e
		}
		receipt, e := json.Marshal(map[string]any{
			"mode": req.Mode, "space": req.TargetSpace, "slot": req.TargetSlot,
			"ticket_slot": consumedTicketSlot, "old": oldLevel, "new": newLevel,
			"outcome": outcome, "amp_type": eq.AmplifyType, "amp_val": eq.AmplifyValue,
			"safe_bonus": eq.SafeUpgradeBonus,
		})
		return updated, receipt, matDeltas, e
	})
	if err != nil {
		return role, nil, res, err
	}
	if !applied {
		var berr error
		bagAfter, berr = inventory.ReadBag(saved.State)
		if berr != nil {
			return role, nil, res, berr
		}
	}
	saved.WireID = role.WireID

	plan := []outboundPacket{
		{"upgrade_item_ack", 1, protocol.CmdUpgradeItem, protocol.UpgradeItemSuccess(res)},
	}
	if upd0, e := buildInventoryUpdateWithEmptiedAndAccount(bagAfter, emptied, touchedAcct); e == nil {
		plan = append(plan, outboundPacket{"upgrade_inventory_updated", 0, 14, upd0})
	}
	if req.TargetSpace == 3 {
		if upd3, e := protocol.US224WornUpdate([][protocol.CurrentItemRecordSize]byte{inventory.EquipmentRow(updatedEquip)}); e == nil {
			plan = append(plan, outboundPacket{"upgrade_worn_updated", 0, 14, upd3})
		}
		if wear != nil && wear.Catalog != nil && saved.WireID != 0 && saved.WireID != 0xffff {
			if fameBody, e := protocol.AdventurerFameUpdate(saved.WireID, wear.Catalog.AdventurerFame(saved.State)); e == nil {
				plan = append(plan, outboundPacket{"upgrade_fame_updated", 0, protocol.AdventurerFameNotiID, fameBody})
			}
		}
		plan = append(plan, statusRecalcPacket("upgrade_status_recalculated"))
	} else if req.TargetSpace == protocol.InsigniaSpace {
		if upd37, e := protocol.US224InsigniaUpdate(bagAfter.InsigniaRows()); e == nil {
			plan = append(plan, outboundPacket{"upgrade_insignia_updated", 0, 14, upd37})
		}
	}
	return saved, plan, res, nil
}

// Verified from US100 PVF etc/upgrade_separate.etc [table].
var separateUpgradeSteps = [8]struct {
	baseWeight uint32
	rate10000  int
}{
	0: {baseWeight: 2, rate10000: 10000},
	1: {baseWeight: 3, rate10000: 5000},
	2: {baseWeight: 4, rate10000: 5000},
	3: {baseWeight: 6, rate10000: 3000},
	4: {baseWeight: 8, rate10000: 3000},
	5: {baseWeight: 13, rate10000: 1500},
	6: {baseWeight: 18, rate10000: 1500},
	7: {baseWeight: 25, rate10000: 750},
}

func separateUpgradeMaterialCost(minLevel, rarity int32, currentLevel byte) uint32 {
	if int(currentLevel) >= len(separateUpgradeSteps) {
		return 0
	}
	baseWeight := float64(separateUpgradeSteps[currentLevel].baseWeight)
	if minLevel < 1 {
		minLevel = 100
	}
	gradeWeight := 51.0
	if minLevel < 96 {
		gradeWeight = float64((minLevel + 1) / 2)
		if gradeWeight < 1 {
			gradeWeight = 1
		}
	}
	rWeights := [8]float64{0.40, 0.70, 1.0, 1.25, 1.40, 1.10, 1.30, 1.40}
	if minLevel >= 96 {
		rWeights = [8]float64{0.40, 0.70, 1.0, 1.40, 1.40, 1.10, 1.40, 1.40}
	}
	need := uint32(math.Ceil(baseWeight * gradeWeight * rarityAt(rWeights, rarity) / 10.0))
	if need < 1 {
		need = 1
	}
	return need
}

// handleSeparateUpgrade answers US v2.24 CMD 430 (0x1ae) for the Refining Furnace (锻造炉).
func handleSeparateUpgrade(
	ctx context.Context,
	store *storage.Store,
	wear *inventory.WearService,
	tickets *catalog.TicketCatalog,
	account int64,
	role storage.Character,
	rawFrame, plaintext []byte,
	rng func(int) int,
) (storage.Character, []outboundPacket, protocol.SeparateUpgradeResult, error) {
	var res protocol.SeparateUpgradeResult
	if store == nil || role.ID == 0 {
		return role, nil, res, fmt.Errorf("separate upgrade requires owned character")
	}
	req, err := protocol.DecodeSeparateUpgrade(plaintext)
	if err != nil {
		return role, nil, res, err
	}
	if rng == nil {
		rng = secureRandInt
	}
	key := fmt.Sprintf("separate430/%d/%d/%d/%x", role.ID, req.TargetSpace, req.TargetSlot, sha256.Sum256(rawFrame))

	var emptied []uint16
	var updatedEquip inventory.BagEquipment
	var bagAfter inventory.Bag

	saved, applied, err := store.CommitCharacterEvent(ctx, account, role.ID, role.ConfigVersion, key, "us100-separate-430-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		emptied = nil
		b, e := inventory.ReadBag(current.State)
		if e != nil {
			return nil, nil, e
		}
		var targetList []inventory.BagEquipment
		if req.TargetSpace == 0 {
			targetList = append([]inventory.BagEquipment(nil), b.Equipment...)
		} else {
			targetList = append([]inventory.BagEquipment(nil), b.Worn...)
		}
		eqIdx := findEquipmentIndex(targetList, req.TargetSlot, req.TargetTemplate)
		if eqIdx < 0 {
			return nil, nil, fmt.Errorf("equipment %d not found at space %d slot %d", req.TargetTemplate, req.TargetSpace, req.TargetSlot)
		}
		eq := targetList[eqIdx]
		oldLevel := eq.SeparateUpgrade
		if oldLevel >= 8 {
			return nil, nil, fmt.Errorf("equipment already at max refine level +%d", oldLevel)
		}
		minLv, rarity := equipmentMeta(wear, eq.Template)

		usedMatSlot := req.MaterialSlot
		var matRem uint32
		newLevel := oldLevel
		var outcome byte = 1

		if req.MaterialSlot != 0xffff {
			slotItem, found := findBagItemAtSlot(b.Items, req.MaterialSlot)
			if !found {
				return nil, nil, fmt.Errorf("no refining material at slot %d", req.MaterialSlot)
			}
			if tickets != nil {
				if tdef, ok := tickets.Tickets[slotItem.Template]; ok && tdef.Kind == "separate" {
					targetLv := int(tdef.Level)
					if tdef.Mode == "increase" {
						targetLv = int(oldLevel) + int(tdef.Level)
						if tdef.MaxLevel >= 0 && targetLv > tdef.MaxLevel {
							targetLv = tdef.MaxLevel
						}
					}
					if targetLv < 1 {
						targetLv = 1
					}
					if targetLv > 8 {
						targetLv = 8
					}
					if tdef.Mode == "fixed" && int(oldLevel) >= targetLv {
						return nil, nil, fmt.Errorf("equipment refine +%d already at or above ticket level +%d", oldLevel, targetLv)
					}
					itemsAfter, _, rem, ce := consumeBagItemOne(b.Items, req.MaterialSlot, slotItem.Template)
					if ce != nil {
						return nil, nil, ce
					}
					b.Items = itemsAfter
					if rem == 0 {
						emptied = append(emptied, req.MaterialSlot)
					}
					matRem = rem
					rate := int(tdef.Rate)
					if rate < 1 {
						rate = 1
					}
					if rate > 100 {
						rate = 100
					}
					if rng(100) < rate {
						outcome = 0
						newLevel = byte(targetLv)
					}
					goto applySeparateResult
				}
			}
			if slotItem.Template == intenseEnergyID {
				need := separateUpgradeMaterialCost(minLv, rarity, oldLevel)
				itemsAfter, sSlot, sRem, emp, ce := consumeBagTemplatePreferSlot(b.Items, req.MaterialSlot, intenseEnergyID, need)
				if ce != nil {
					return nil, nil, ce
				}
				b.Items = itemsAfter
				emptied = append(emptied, emp...)
				usedMatSlot = sSlot
				matRem = sRem
			} else {
				// Portable refiner consumable
				itemsAfter, _, rem, ce := consumeBagItemOne(b.Items, req.MaterialSlot, slotItem.Template)
				if ce != nil {
					return nil, nil, ce
				}
				b.Items = itemsAfter
				if rem == 0 {
					emptied = append(emptied, req.MaterialSlot)
				}
				matRem = rem
			}
		}

		if rng(10000) < separateUpgradeSteps[oldLevel].rate10000 {
			outcome = 0
			newLevel = oldLevel + 1
		}

	applySeparateResult:
		eq.SeparateUpgrade = newLevel
		targetList[eqIdx] = eq
		if req.TargetSpace == 0 {
			b.Equipment = targetList
		} else {
			b.Worn = targetList
		}
		updatedEquip = eq
		bagAfter = b

		res = protocol.SeparateUpgradeResult{
			MaterialSlot:      usedMatSlot,
			MaterialRemaining: matRem,
			OldLevel:          oldLevel,
			Outcome:           outcome,
			NewLevel:          newLevel,
			TargetSpace:       req.TargetSpace,
			TargetSlot:        req.TargetSlot,
		}

		updated, e := inventory.SaveBag(current.State, b)
		if e != nil {
			return nil, nil, e
		}
		receipt, e := json.Marshal(map[string]any{
			"space": req.TargetSpace, "slot": req.TargetSlot,
			"mat_slot": usedMatSlot, "old": oldLevel, "new": newLevel, "outcome": outcome,
		})
		return updated, receipt, e
	})
	if err != nil {
		return role, nil, res, err
	}
	if !applied {
		var berr error
		bagAfter, berr = inventory.ReadBag(saved.State)
		if berr != nil {
			return role, nil, res, berr
		}
	}
	saved.WireID = role.WireID

	plan := []outboundPacket{
		{"separate_upgrade_ack", 1, protocol.CmdSeparateUpgrade, protocol.SeparateUpgradeSuccess(res)},
	}
	if upd0, e := buildInventoryUpdateWithEmptied(bagAfter, emptied); e == nil {
		plan = append(plan, outboundPacket{"separate_upgrade_inventory_updated", 0, 14, upd0})
	}
	if req.TargetSpace == 3 {
		if upd3, e := protocol.US224WornUpdate([][protocol.CurrentItemRecordSize]byte{inventory.EquipmentRow(updatedEquip)}); e == nil {
			plan = append(plan, outboundPacket{"separate_upgrade_worn_updated", 0, 14, upd3})
		}
		if wear != nil && wear.Catalog != nil && saved.WireID != 0 && saved.WireID != 0xffff {
			if fameBody, e := protocol.AdventurerFameUpdate(saved.WireID, wear.Catalog.AdventurerFame(saved.State)); e == nil {
				plan = append(plan, outboundPacket{"separate_upgrade_fame_updated", 0, protocol.AdventurerFameNotiID, fameBody})
			}
		}
		plan = append(plan, statusRecalcPacket("separate_upgrade_status_recalculated"))
	}
	return saved, plan, res, nil
}

type remodelRule struct {
	failRate   int // per 100,000
	matQty     uint32
	keepPct    int // out of fail weight 100,000
	downPct    int // out of fail weight 100,000
	destroyPct int // out of fail weight 100,000
}

// Verified from US100 PVF etc/upgrade_remodel.etc [table for remodel].
func remodelRuleForLevel(lv byte) remodelRule {
	switch {
	case lv == 0:
		return remodelRule{failRate: 35000, matQty: 5, keepPct: 100000}
	case lv == 1:
		return remodelRule{failRate: 55000, matQty: 10, keepPct: 80000, downPct: 20000}
	case lv == 2:
		return remodelRule{failRate: 75000, matQty: 16, keepPct: 70000, downPct: 30000}
	case lv == 3:
		return remodelRule{failRate: 80000, matQty: 24, keepPct: 40000, downPct: 60000}
	case lv == 4 || lv == 5:
		return remodelRule{failRate: 85000, matQty: 24, keepPct: 50000, destroyPct: 50000}
	default:
		return remodelRule{failRate: 90000, matQty: 30, keepPct: 10000, downPct: 30000, destroyPct: 60000}
	}
}

// Verified from US100 PVF etc/upgrade_remodel.etc ([cost]/[cost 100lv]/[cost weights by rarity]/[type]/[cost weight by upgrade level]).
func remodelGoldCost(minLevel, rarity int32, currentLevel byte, isWeapon bool) uint32 {
	if minLevel < 0 {
		minLevel = 0
	}
	base := float64(normalUpgradeBaseCost[101])
	if int(minLevel) < len(normalUpgradeBaseCost) && minLevel < 96 {
		base = float64(normalUpgradeBaseCost[minLevel])
	}
	rWeights := [8]float64{0.50, 1.50, 3.0, 5.0, 8.0, 4.0, 6.0, 1.0}
	if minLevel >= 96 {
		rWeights = [8]float64{0.50, 1.50, 3.0, 8.0, 8.0, 4.0, 8.0, 8.0}
	}
	lvWeights := [7]float64{1.30, 1.45, 1.60, 1.75, 2.40, 3.50, 4.20}
	lw := lvWeights[len(lvWeights)-1]
	if int(currentLevel) < len(lvWeights) {
		lw = lvWeights[currentLevel]
	}
	typeMult := 1.20
	_ = isWeapon
	v := math.Round(base * rarityAt(rWeights, rarity) * typeMult * lw)
	if v < 0 {
		return 0
	}
	return uint32(v)
}

// handleRemodelItem answers US v2.24 CMD 1734 (0x6c6) for Equipment Modification (装备改造).
func handleRemodelItem(
	ctx context.Context,
	store *storage.Store,
	wear *inventory.WearService,
	account int64,
	role storage.Character,
	rawFrame, plaintext []byte,
	rng func(int) int,
) (storage.Character, []outboundPacket, protocol.UpgradeItemResult, error) {
	var res protocol.UpgradeItemResult
	if store == nil || role.ID == 0 {
		return role, nil, res, fmt.Errorf("remodel item requires owned character")
	}
	req, err := protocol.DecodeRemodelItem(plaintext)
	if err != nil {
		return role, nil, res, err
	}
	if rng == nil {
		rng = secureRandInt
	}
	key := fmt.Sprintf("remodel1734/%d/%d/%d/%x", role.ID, req.TargetSpace, req.TargetSlot, sha256.Sum256(rawFrame))

	var emptied []uint16
	var updatedEquip inventory.BagEquipment
	var destroyed bool
	var bagAfter inventory.Bag

	saved, applied, err := store.CommitCharacterEvent(ctx, account, role.ID, role.ConfigVersion, key, "us100-remodel-1734-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		emptied = nil
		destroyed = false
		b, e := inventory.ReadBag(current.State)
		if e != nil {
			return nil, nil, e
		}
		var targetList []inventory.BagEquipment
		if req.TargetSpace == 0 {
			targetList = append([]inventory.BagEquipment(nil), b.Equipment...)
		} else {
			targetList = append([]inventory.BagEquipment(nil), b.Worn...)
		}
		eqIdx := findEquipmentIndex(targetList, req.TargetSlot, req.TargetTemplate)
		if eqIdx < 0 {
			return nil, nil, fmt.Errorf("equipment %d not found at space %d slot %d", req.TargetTemplate, req.TargetSpace, req.TargetSlot)
		}
		eq := targetList[eqIdx]
		oldLevel := eq.EffectiveUpgrade()
		if oldLevel >= 31 {
			return nil, nil, fmt.Errorf("equipment already at max remodel level +%d", oldLevel)
		}
		minLv, rarity := equipmentMeta(wear, eq.Template)
		isWeapon := isUpgradeWeapon(wear, req.TargetSpace, req.TargetSlot, eq.Template)
		rule := remodelRuleForLevel(oldLevel)
		goldCost := remodelGoldCost(minLv, rarity, oldLevel, isWeapon)
		if b.Gold < goldCost {
			return nil, nil, fmt.Errorf("insufficient gold for remodel: have %d need %d", b.Gold, goldCost)
		}

		itemsAfter, matSlot, matRem, emp, ce := consumeBagTemplatePreferSlot(b.Items, req.MaterialSlot, ancientWisdomRemainsID, rule.matQty)
		if ce != nil {
			return nil, nil, ce
		}
		b.Items = itemsAfter
		b.Gold -= goldCost
		emptied = append(emptied, emp...)

		newLevel := oldLevel
		var outcome byte = 1
		var returnItems []protocol.UpgradeReturnItem

		if rng(100000) >= rule.failRate {
			outcome = 0
			newLevel = oldLevel + 1
		} else {
			subRoll := rng(100000)
			switch {
			case subRoll < rule.keepPct:
				outcome = 1
				newLevel = oldLevel
			case subRoll < rule.keepPct+rule.downPct:
				outcome = 2
				if oldLevel > 0 {
					newLevel = oldLevel - 1
				}
			default:
				outcome = 3
				newLevel = 0
				destroyed = true
				targetList = append(targetList[:eqIdx], targetList[eqIdx+1:]...)
				if req.TargetSpace == 0 {
					emptied = append(emptied, req.TargetSlot)
				}
				const breakBonusAmount uint32 = 3
				if matSlot != 0xffff {
					placed := false
					for idx := range b.Items {
						if b.Items[idx].Slot == matSlot && b.Items[idx].Template == ancientWisdomRemainsID {
							b.Items[idx].Amount += breakBonusAmount
							matRem = b.Items[idx].Amount
							placed = true
							break
						}
					}
					if !placed {
						b.Items = append(b.Items, inventory.BagItem{
							Slot:     matSlot,
							Template: ancientWisdomRemainsID,
							Amount:   breakBonusAmount,
						})
						matRem = breakBonusAmount
						filteredEmp := make([]uint16, 0, len(emptied))
						for _, es := range emptied {
							if es != matSlot {
								filteredEmp = append(filteredEmp, es)
							}
						}
						emptied = filteredEmp
					}
					returnItems = append(returnItems, protocol.UpgradeReturnItem{
						Slot:     matSlot,
						Template: ancientWisdomRemainsID,
						Amount:   breakBonusAmount,
					})
				}
			}
		}

		if !destroyed {
			eq.Upgrade = newLevel
			targetList[eqIdx] = eq
			updatedEquip = eq
		}
		if req.TargetSpace == 0 {
			b.Equipment = targetList
		} else {
			b.Worn = targetList
		}
		bagAfter = b

		res = protocol.UpgradeItemResult{
			Mode:            0,
			TicketSlot:      matSlot,
			TicketRemaining: matRem,
			ProtectSlot:     0xffff,
			UseTicketType:   0,
			OldLevel:        oldLevel,
			Outcome:         outcome,
			NewLevel:        newLevel,
			TargetSpace:     req.TargetSpace,
			TargetSlot:      req.TargetSlot,
			AuxSlot:         0xffff,
			AuxRemaining:    0,
			ReturnItems:     returnItems,
		}

		updated, e := inventory.SaveBag(current.State, b)
		if e != nil {
			return nil, nil, e
		}
		receipt, e := json.Marshal(map[string]any{
			"space": req.TargetSpace, "slot": req.TargetSlot,
			"mat_slot": matSlot, "old": oldLevel, "new": newLevel, "outcome": outcome,
		})
		return updated, receipt, e
	})
	if err != nil {
		return role, nil, res, err
	}
	if !applied {
		var berr error
		bagAfter, berr = inventory.ReadBag(saved.State)
		if berr != nil {
			return role, nil, res, berr
		}
	}
	saved.WireID = role.WireID

	plan := []outboundPacket{
		{"remodel_item_ack", 1, protocol.CmdRemodelItem, protocol.UpgradeItemSuccess(res)},
	}
	if upd0, e := buildInventoryUpdateWithEmptied(bagAfter, emptied); e == nil {
		plan = append(plan, outboundPacket{"remodel_item_inventory_updated", 0, 14, upd0})
	}
	if req.TargetSpace == 3 {
		var row3 [protocol.CurrentItemRecordSize]byte
		if destroyed {
			row3 = protocol.EmptySlotItem(req.TargetSlot)
		} else {
			row3 = inventory.EquipmentRow(updatedEquip)
		}
		if upd3, e := protocol.US224WornUpdate([][protocol.CurrentItemRecordSize]byte{row3}); e == nil {
			plan = append(plan, outboundPacket{"remodel_item_worn_updated", 0, 14, upd3})
		}
		if wear != nil && wear.Catalog != nil && saved.WireID != 0 && saved.WireID != 0xffff {
			if fameBody, e := protocol.AdventurerFameUpdate(saved.WireID, wear.Catalog.AdventurerFame(saved.State)); e == nil {
				plan = append(plan, outboundPacket{"remodel_item_fame_updated", 0, protocol.AdventurerFameNotiID, fameBody})
			}
		}
		plan = append(plan, statusRecalcPacket("remodel_item_status_recalculated"))
	}
	return saved, plan, res, nil
}

// handlePurifyItem answers US v2.24 CMD 204 (ENUM_CMDPACKET_PURIFY_ITEM).
func handlePurifyItem(
	ctx context.Context,
	store *storage.Store,
	wear *inventory.WearService,
	tickets *catalog.TicketCatalog,
	account int64,
	role storage.Character,
	rawFrame, plaintext []byte,
	rng func(int) int,
) (storage.Character, []outboundPacket, error) {
	if store == nil || role.ID == 0 {
		return role, nil, fmt.Errorf("purify requires owned character")
	}
	req, err := protocol.DecodePurifyItem(plaintext)
	if err != nil {
		return role, nil, err
	}
	if rng == nil {
		rng = secureRandInt
	}
	key := fmt.Sprintf("purify204/%d/%d/%d/%x", role.ID, req.TargetSlot, req.MaterialSlot, sha256.Sum256(rawFrame))

	var matRem uint32
	var ampType byte
	var ampVal uint16
	var bagAfter inventory.Bag

	saved, _, err := store.CommitCharacterEvent(ctx, account, role.ID, role.ConfigVersion, key, "us100-purify-204-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		b, e := inventory.ReadBag(current.State)
		if e != nil {
			return nil, nil, e
		}
		eqIdx := findEquipmentIndex(b.Equipment, req.TargetSlot, req.TargetTemplate)
		if eqIdx < 0 {
			return nil, nil, fmt.Errorf("equipment %d not found at slot %d", req.TargetTemplate, req.TargetSlot)
		}
		itemsAfter, _, rem, ce := consumeBagItemOne(b.Items, req.MaterialSlot, req.MaterialTemplate)
		if ce != nil {
			return nil, nil, ce
		}
		eq := b.Equipment[eqIdx]
		if req.MaterialTemplate == 50061293 {
			// 50061293: Otherverse Energy Extinguisher [Event] clears Dimensional stat.
			ampType = 0
			ampVal = 0
		} else {
			minLv, rarity := equipmentMeta(wear, eq.Template)
			ampType = byte(1 + rng(4))
			ampVal = tickets.ComputeAmplifyValue(minLv, rarity, eq.Upgrade)
		}
		eq.AmplifyType = ampType
		eq.AmplifyValue = ampVal
		b.Equipment = append([]inventory.BagEquipment(nil), b.Equipment...)
		b.Equipment[eqIdx] = eq
		b.Items = itemsAfter
		matRem = rem
		bagAfter = b

		updated, e := inventory.SaveBag(current.State, b)
		if e != nil {
			return nil, nil, e
		}
		receipt, e := json.Marshal(map[string]any{"slot": req.TargetSlot, "mat_slot": req.MaterialSlot, "amp_type": ampType, "amp_val": ampVal})
		return updated, receipt, e
	})
	if err != nil {
		return role, nil, err
	}
	saved.WireID = role.WireID

	rows := bagAfter.Rows()
	if matRem == 0 {
		rows = append(rows, protocol.EmptySlotItem(req.MaterialSlot))
		sort.Slice(rows, func(i, j int) bool {
			return binary.LittleEndian.Uint16(rows[i][:]) < binary.LittleEndian.Uint16(rows[j][:])
		})
	}
	plan := []outboundPacket{
		{"purify_item_ack", 1, protocol.CmdPurifyItem, protocol.PurifyItemSuccess(req.MaterialSlot, matRem, req.TargetSlot, ampType, ampVal)},
	}
	if upd, e := protocol.US224InventoryUpdate(rows); e == nil {
		plan = append(plan, outboundPacket{"purify_inventory_updated", 0, 14, upd})
	}
	return saved, plan, nil
}

// handleInvestAmplifyOption answers US v2.24 CMD 205 (ENUM_CMDPACKET_INVEST_ITEM_AMPLIFY_OPTION),
// used by Golden/Silver Amplification Grimoires to grant Dimensional stats (+ initial amplify level).
func handleInvestAmplifyOption(
	ctx context.Context,
	store *storage.Store,
	wear *inventory.WearService,
	tickets *catalog.TicketCatalog,
	account int64,
	role storage.Character,
	rawFrame, plaintext []byte,
	rng func(int) int,
) (storage.Character, []outboundPacket, error) {
	if store == nil || role.ID == 0 {
		return role, nil, fmt.Errorf("invest amplify requires owned character")
	}
	req, err := protocol.DecodeInvestAmplifyOption(plaintext)
	if err != nil {
		return role, nil, err
	}
	if rng == nil {
		rng = secureRandInt
	}
	key := fmt.Sprintf("invest205/%d/%d/%d/%d/%x", role.ID, req.Mode, req.TargetSlot, req.MaterialSlot, sha256.Sum256(rawFrame))

	var matRem uint32
	var ampType byte
	var ampVal uint16
	var newUpgrade byte
	var bagAfter inventory.Bag

	saved, _, err := store.CommitCharacterEvent(ctx, account, role.ID, role.ConfigVersion, key, "us100-invest-205-v1", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		b, e := inventory.ReadBag(current.State)
		if e != nil {
			return nil, nil, e
		}
		eqIdx := findEquipmentIndex(b.Equipment, req.TargetSlot, req.TargetTemplate)
		if eqIdx < 0 {
			return nil, nil, fmt.Errorf("equipment %d not found at slot %d", req.TargetTemplate, req.TargetSlot)
		}
		itemsAfter, matTpl, rem, ce := consumeBagItemOne(b.Items, req.MaterialSlot, req.MaterialTemplate)
		if ce != nil {
			return nil, nil, ce
		}
		if req.ChosenStat >= 1 && req.ChosenStat <= 4 {
			ampType = req.ChosenStat
		} else {
			ampType = byte(1 + rng(4))
		}
		eq := b.Equipment[eqIdx]
		if req.Mode == 2 {
			newUpgrade = rollGrimoireLevel(tickets, matTpl, rng)
		} else if matTpl == 50061291 || (req.Mode == 1 && eq.Upgrade > 0) {
			// Conversion Spell preserves existing amplification level.
			newUpgrade = eq.Upgrade
		} else {
			newUpgrade = 0
		}
		minLv, rarity := equipmentMeta(wear, eq.Template)
		ampVal = tickets.ComputeAmplifyValue(minLv, rarity, newUpgrade)
		eq.AmplifyType = ampType
		eq.AmplifyValue = ampVal
		eq.Upgrade = newUpgrade
		b.Equipment = append([]inventory.BagEquipment(nil), b.Equipment...)
		b.Equipment[eqIdx] = eq
		b.Items = itemsAfter
		matRem = rem
		bagAfter = b

		updated, e := inventory.SaveBag(current.State, b)
		if e != nil {
			return nil, nil, e
		}
		receipt, e := json.Marshal(map[string]any{
			"mode": req.Mode, "slot": req.TargetSlot, "mat_slot": req.MaterialSlot,
			"amp_type": ampType, "amp_val": ampVal, "upgrade": newUpgrade,
		})
		return updated, receipt, e
	})
	if err != nil {
		return role, nil, err
	}
	saved.WireID = role.WireID

	rows := bagAfter.Rows()
	if matRem == 0 {
		rows = append(rows, protocol.EmptySlotItem(req.MaterialSlot))
		sort.Slice(rows, func(i, j int) bool {
			return binary.LittleEndian.Uint16(rows[i][:]) < binary.LittleEndian.Uint16(rows[j][:])
		})
	}
	plan := []outboundPacket{
		{"invest_amplify_ack", 1, protocol.CmdInvestAmplifyOption, protocol.InvestAmplifyOptionSuccess(req.Mode, req.MaterialSlot, matRem, req.TargetSlot, ampType, ampVal, newUpgrade)},
	}
	if upd, e := protocol.US224InventoryUpdate(rows); e == nil {
		plan = append(plan, outboundPacket{"invest_amplify_inventory_updated", 0, 14, upd})
	}
	return saved, plan, nil
}

func rollGrimoireLevel(tickets *catalog.TicketCatalog, tpl uint32, rng func(int) int) byte {
	if tickets != nil {
		if t, ok := tickets.Tickets[tpl]; ok && len(t.RandomValues) > 0 {
			total := 0
			for _, pair := range t.RandomValues {
				if pair[1] > 0 {
					total += pair[1]
				}
			}
			if total > 0 {
				pick := rng(total)
				acc := 0
				for _, pair := range t.RandomValues {
					if pair[1] <= 0 {
						continue
					}
					acc += pair[1]
					if pick < acc {
						lv := pair[0]
						if lv < 0 {
							lv = 0
						}
						if lv > 15 {
							lv = 15
						}
						return byte(lv)
					}
				}
			}
		}
	}
	// Default Golden Grimoire range (+3..+6).
	return byte(3 + rng(4))
}

func loadTicketCatalog(lootPath, boosterPath string) (*catalog.TicketCatalog, string) {
	cands := []string{}
	if boosterPath != "" {
		cands = append(cands, fmt.Sprintf("%s/tickets.generated.json", dirOf(boosterPath)))
	}
	if lootPath != "" {
		cands = append(cands, fmt.Sprintf("%s/tickets.generated.json", dirOf(lootPath)))
	}
	cands = append(cands, "configs/us100/tickets.generated.json")
	for _, p := range cands {
		if tc, err := catalog.LoadTickets(p); err == nil {
			return tc, p
		}
	}
	return nil, ""
}

func dirOf(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' || p[i] == '\\' {
			return p[:i]
		}
	}
	return "."
}

var _ = time.Second
