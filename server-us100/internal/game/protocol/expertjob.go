package protocol

import (
	"encoding/binary"
	"fmt"
)

const (
	NotiExpertJobInfo        uint16 = 205  // 0x0cd — handler 0x14351f4b0
	CmdExpertJobRepair       uint16 = 236  // 0x0ec — ACK 0x1434b9670
	CmdExpertJobCraft        uint16 = 238  // 0x0ee — sender 0x144a33690, ACK 0x1434a2b20
	CmdExpertJobGiveUp       uint16 = 239  // 0x0ef — sender 0x1431b3d2d, ACK 0x1434ac950
	CmdExpertJobUpgrade      uint16 = 240  // 0x0f0 — sender 0x1448f1a13, ACK 0x1434c8280
	CmdExpertJobRepairSelf   uint16 = 603  // 0x25b — sender 0x1448f160a, ACK 0x1434b9cc0
	CmdExpertJobEnchantCraft uint16 = 1929 // 0x789 — sender 0x14323b588, ACK 0x1404a1060

	ExpertJobEnchanter    byte = 1
	ExpertJobAlchemist    byte = 2
	ExpertJobDisassembler byte = 3
	// ExpertJobAnimator (4) is declared in soul_extraction.go.
)

type ExpertJobCraftRequest struct {
	RecipeID uint32
	Count    uint16
	CardSlot uint16
}

type ExpertJobCraftOutput struct {
	Template       uint32
	PerCraftAmount uint32
}

type ExpertJobEnchantCraftRequest struct {
	CardSlot   uint32
	TargetSlot uint32
	Count      uint32
}

// NotiExpertJobInfoPayload encodes NOTI 205 (0x0cd, handler 0x14351f4b0):
//   u8  giveupCount
//   u8  job (0=none, 1=enchanter, 2=alchemist, 3=disassembler, 4=animator)
//   if job == 3: u32 shopLevel, u32 shopEndurance
//   if job in {1, 2, 4}:
//     u8  recipeCount
//     recipeCount * u32 recipeID
//     if job == 1:
//       u8  rarityCount (NOTE: client appends without clearing on repeat NOTI 205!)
//       rarityCount * u8 rarity
//       u32 shopLevel, u32 shopEndurance
func NotiExpertJobInfoPayload(giveupCount, job byte, recipes []uint32, rarityRecipes []byte, shopLevel, shopEndurance uint32) []byte {
	p := []byte{giveupCount, job}
	switch job {
	case ExpertJobDisassembler:
		p = add32(p, shopLevel)
		p = add32(p, shopEndurance)
	case ExpertJobEnchanter, ExpertJobAlchemist, ExpertJobAnimator:
		rcpLen := len(recipes)
		if rcpLen > 255 {
			rcpLen = 255
		}
		p = append(p, byte(rcpLen))
		for i := 0; i < rcpLen; i++ {
			p = add32(p, recipes[i])
		}
		if job == ExpertJobEnchanter {
			rarLen := len(rarityRecipes)
			if rarLen > 255 {
				rarLen = 255
			}
			p = append(p, byte(rarLen))
			for i := 0; i < rarLen; i++ {
				p = append(p, rarityRecipes[i])
			}
			p = add32(p, shopLevel)
			p = add32(p, shopEndurance)
		}
	}
	return p
}

// DecodeExpertJobCraft parses CMD 238 (0x0ee, sender 0x144a33690):
//   u32 recipeID, u16 count, u16 cardSlot (0xffff when unused).
func DecodeExpertJobCraft(p []byte) (ExpertJobCraftRequest, error) {
	var req ExpertJobCraftRequest
	if len(p) != 8 && len(p) != 16 {
		return req, fmt.Errorf("invalid expert job craft request length %d", len(p))
	}
	for _, b := range p[8:] {
		if b != 0 {
			return req, fmt.Errorf("nonzero expert job craft padding")
		}
	}
	req.RecipeID = binary.LittleEndian.Uint32(p[0:4])
	req.Count = binary.LittleEndian.Uint16(p[4:6])
	req.CardSlot = binary.LittleEndian.Uint16(p[6:8])
	if req.RecipeID == 0 || req.Count == 0 || req.Count > 9999 {
		return ExpertJobCraftRequest{}, fmt.Errorf("invalid expert job craft parameters recipe=%d count=%d", req.RecipeID, req.Count)
	}
	return req, nil
}

// ExpertJobCraftSuccess encodes ACK 238 (0x0ee, handler 0x1434a2b20).
// IMPORTANT: client (0x144a27995) multiplies (successCount + bonusCount) * PerCraftAmount.
func ExpertJobCraftSuccess(items []ExpertJobCraftOutput, successCount, failCount uint32, bonusCount byte) []byte {
	n := len(items)
	if n > 255 {
		n = 255
	}
	p := []byte{1, byte(n)}
	for i := 0; i < n; i++ {
		p = add32(p, items[i].Template)
		p = add32(p, items[i].PerCraftAmount)
	}
	p = add32(p, successCount)
	p = add32(p, failCount)
	p = append(p, bonusCount)
	return p
}

// ExpertJobCraftRefusal encodes a failed ACK 238 / 1929 / 239 / 236 / 240 / 603.
func ExpertJobCraftRefusal(errCode uint16) []byte {
	return add16([]byte{0}, errCode)
}

// DecodeExpertJobEnchantCraft parses CMD 1929 (0x789, sender 0x14323b588):
//   u32 cardSlot, u32 targetSlot, u32 count.
func DecodeExpertJobEnchantCraft(p []byte) (ExpertJobEnchantCraftRequest, error) {
	var req ExpertJobEnchantCraftRequest
	if len(p) != 12 && len(p) != 16 {
		return req, fmt.Errorf("invalid enchant craft request length %d", len(p))
	}
	for _, b := range p[12:] {
		if b != 0 {
			return req, fmt.Errorf("nonzero enchant craft padding")
		}
	}
	req.CardSlot = binary.LittleEndian.Uint32(p[0:4])
	req.TargetSlot = binary.LittleEndian.Uint32(p[4:8])
	req.Count = binary.LittleEndian.Uint32(p[8:12])
	if req.Count == 0 || req.Count > 100 {
		return ExpertJobEnchantCraftRequest{}, fmt.Errorf("invalid enchant craft count %d", req.Count)
	}
	return req, nil
}

// ExpertJobEnchantCraftSuccess encodes ACK 1929 (0x789, handler 0x1404a1060).
func ExpertJobEnchantCraftSuccess(items []ExpertJobCraftOutput) []byte {
	n := len(items)
	if n > 255 {
		n = 255
	}
	p := []byte{1, byte(n)}
	for i := 0; i < n; i++ {
		p = add32(p, items[i].Template)
		p = add32(p, items[i].PerCraftAmount)
	}
	return p
}

// ExpertJobGiveUpSuccess encodes ACK 239 (0x0ef, handler 0x1434ac950):
//   u8(1), u32(newGold), u8(giveupCount), u8(0).
func ExpertJobGiveUpSuccess(newGold uint32, giveupCount byte) []byte {
	p := add32([]byte{1}, newGold)
	return append(p, giveupCount, 0)
}

// ExpertJobRepairSuccess encodes ACK 236 (0x0ec, handler 0x1434b9670):
//   u8(1), u32(newGold), u32(newEndurance).
func ExpertJobRepairSuccess(newGold, newEndurance uint32) []byte {
	return add32(add32([]byte{1}, newGold), newEndurance)
}

// ExpertJobRepairSelfSuccess encodes ACK 603 (0x25b, handler 0x1434b9cc0): u8(1).
func ExpertJobRepairSelfSuccess() []byte {
	return []byte{1}
}

// ExpertJobUpgradeSuccess encodes ACK 240 (0x0f0, handler 0x1434c8280):
//   u8(1), u32(newGold), u32(newLevel), u32(newEndurance).
func ExpertJobUpgradeSuccess(newGold, newLevel, newEndurance uint32) []byte {
	return add32(add32(add32([]byte{1}, newGold), newLevel), newEndurance)
}
