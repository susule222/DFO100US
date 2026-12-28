package protocol

import (
	"encoding/binary"
	"fmt"
)

const (
	NotiPersonalShopList     uint16 = 202  // 0x0ca — handler 0x143529cc0
	NotiPersonalShopUpdate   uint16 = 203  // 0x0cb — handler 0x143525b90
	NotiExpertJobInfo        uint16 = 205  // 0x0cd — handler 0x14351f4b0
	CmdPersonalDisassemble   uint16 = 235  // 0x0eb — sender 0x143b36d48, ACK 0x1434baa40
	CmdExpertJobRepair       uint16 = 236  // 0x0ec — ACK 0x1434b9670
	CmdExpertJobAction       uint16 = 237  // 0x0ed — sender 0x143907205/0x143985166, ACK 0x1434c5170
	CmdExpertJobCraft        uint16 = 238  // 0x0ee — sender 0x144a33690, ACK 0x1434a2b20
	CmdExpertJobGiveUp       uint16 = 239  // 0x0ef — sender 0x1431b3d2d, ACK 0x1434ac950
	CmdExpertJobUpgrade      uint16 = 240  // 0x0f0 — sender 0x1448f1a13, ACK 0x1434c8280
	NotiPersonalShopOpened   uint16 = 525  // 0x20d — handler 0x14351bdf0
	NotiPersonalShopClosed   uint16 = 526  // 0x20e — handler 0x14351b440 -> 0x143229120
	CmdPersonalShopOpen      uint16 = 590  // 0x24e — sender 0x14322b810, ACK 0x1434a3930
	CmdPersonalShopEnter     uint16 = 591  // 0x24f — sender 0x143229920, ACK 0x1434a8030
	CmdPersonalShopClose     uint16 = 592  // 0x250 — sender 0x14322ba00 (closed via NOTI 526)
	CmdPersonalEnchant       uint16 = 593  // 0x251 — sender 0x143281880, ACK 0x1434cb810
	CmdExpertJobRepairSelf   uint16 = 603  // 0x25b — sender 0x1448f160a, ACK 0x1434b9cc0
	CmdExpertJobEnchantCraft uint16 = 1929 // 0x789 — sender 0x14323b588, ACK 0x1404a1060

	ExpertJobEnchanter    byte = 1
	ExpertJobAlchemist    byte = 2
	ExpertJobDisassembler byte = 3
	// ExpertJobAnimator (4) is declared in soul_extraction.go.

	PersonalShopTypeDisassembler byte = 0 // client 0x14351bef4: 0 -> Job 3 (Disassembler)
	PersonalShopTypeEnchanter    byte = 3 // client 0x14351befc: 3 -> Job 1 (Enchanter)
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
//
//	u8  giveupCount
//	u8  job (0=none, 1=enchanter, 2=alchemist, 3=disassembler, 4=animator)
//	if job == 3: u32 shopLevel, u32 shopEndurance
//	if job in {1, 2, 4}:
//	  u8  recipeCount
//	  recipeCount * u32 recipeID
//	  if job == 1:
//	    u8  rarityCount (NOTE: client appends without clearing on repeat NOTI 205!)
//	    rarityCount * u8 rarity
//	    u32 shopLevel, u32 shopEndurance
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
//
//	u32 recipeID, u16 count, u16 cardSlot (0xffff when unused).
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
//
//	u32 cardSlot, u32 targetSlot, u32 count.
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
//
//	u8(1), u32(newGold), u8(giveupCount), u8(0).
func ExpertJobGiveUpSuccess(newGold uint32, giveupCount byte) []byte {
	p := add32([]byte{1}, newGold)
	return append(p, giveupCount, 0)
}

// ExpertJobRepairSuccess encodes ACK 236 (0x0ec, handler 0x1434b9670):
//
//	u8(1), u32(newGold), u32(newEndurance).
func ExpertJobRepairSuccess(newGold, newEndurance uint32) []byte {
	return add32(add32([]byte{1}, newGold), newEndurance)
}

// ExpertJobRepairSelfSuccess encodes ACK 603 (0x25b, handler 0x1434b9cc0): u8(1).
func ExpertJobRepairSelfSuccess() []byte {
	return []byte{1}
}

// ExpertJobUpgradeSuccess encodes ACK 240 (0x0f0, handler 0x1434c8280):
//
//	u8(1), u32(newGold), u32(newLevel), u32(newEndurance).
func ExpertJobUpgradeSuccess(newGold, newLevel, newEndurance uint32) []byte {
	return add32(add32(add32([]byte{1}, newGold), newLevel), newEndurance)
}

// --- Personal Shop (Disassembler / Enchanter) Wire Codec ---

type PersonalShopWireInfo struct {
	ShopType    byte
	OwnerWireID uint16
	ShopLevel   byte
	TownID      uint32
	AreaID      uint32
	X           uint16
	Y           uint16
	Fee         uint32
	SkinParam   byte
	Rarities    []byte
}

type PersonalShopOpenRequest struct {
	ShopType  byte
	LevelByte byte
	Title     string
	Fee       uint32
	X         uint16
	Y         uint16
	SkinParam uint16
}

// DecodePersonalShopOpen parses CMD 590 (0x24e, sender 0x14322b810):
//
//	u8 shopType (0=Disassembler, 3=Enchanter), string title/level, u32 fee, u16 x, u16 y, u16 skinParam.
func DecodePersonalShopOpen(p []byte) (PersonalShopOpenRequest, error) {
	var req PersonalShopOpenRequest
	if len(p) < 15 {
		return req, fmt.Errorf("personal shop open request truncated (%d bytes)", len(p))
	}
	req.ShopType = p[0]
	if req.ShopType != PersonalShopTypeDisassembler && req.ShopType != PersonalShopTypeEnchanter {
		return req, fmt.Errorf("unsupported personal shop type %d", req.ShopType)
	}
	strLen := int(binary.LittleEndian.Uint32(p[1:5]))
	if strLen < 0 || strLen > 256 || 5+strLen+10 > len(p) {
		return req, fmt.Errorf("invalid personal shop title length %d (packet %d bytes)", strLen, len(p))
	}
	strBytes := p[5 : 5+strLen]
	req.Title = string(strBytes)
	if strLen >= 1 {
		req.LevelByte = strBytes[0]
	}
	off := 5 + strLen
	req.Fee = binary.LittleEndian.Uint32(p[off : off+4])
	req.X = binary.LittleEndian.Uint16(p[off+4 : off+6])
	req.Y = binary.LittleEndian.Uint16(p[off+6 : off+8])
	req.SkinParam = binary.LittleEndian.Uint16(p[off+8 : off+10])
	return req, nil
}

type PersonalShopEnterRequest struct {
	OwnerWireID uint16
}

// DecodePersonalShopEnter parses CMD 591 (0x24f, sender 0x143229920):
//
//	u16 ownerWireID (+ optional zero cipher padding).
func DecodePersonalShopEnter(p []byte) (PersonalShopEnterRequest, error) {
	var req PersonalShopEnterRequest
	if len(p) < 2 {
		return req, fmt.Errorf("personal shop enter request truncated (%d bytes)", len(p))
	}
	req.OwnerWireID = binary.LittleEndian.Uint16(p[0:2])
	if req.OwnerWireID == 0 || req.OwnerWireID == 0xffff {
		return req, fmt.Errorf("invalid personal shop owner id %d", req.OwnerWireID)
	}
	return req, nil
}

type PersonalDisassembleRequest struct {
	OwnerWireID uint16
	Space       byte
	Items       []DisjointItem
}

// DecodePersonalDisassemble parses CMD 235 (0x0eb, sender 0x143b36d10):
//
//	u16 ownerWireID, u8 space, u8 count, count*(u16 slot, u32 template).
func DecodePersonalDisassemble(p []byte) (PersonalDisassembleRequest, error) {
	var req PersonalDisassembleRequest
	if len(p) < 4 {
		return req, fmt.Errorf("personal disassemble request truncated (%d bytes)", len(p))
	}
	owner := binary.LittleEndian.Uint16(p[0:2])
	space := p[2]
	count := int(p[3])
	if owner == 0 || owner == 0xffff {
		return req, fmt.Errorf("invalid disassembler owner id %d", owner)
	}
	if space != 0 && space != 1 {
		return req, fmt.Errorf("unsupported personal disassemble space %d", space)
	}
	if count == 0 || count > 64 {
		return req, fmt.Errorf("invalid personal disassemble count %d", count)
	}
	need := 4 + count*6
	if len(p) < need {
		return req, fmt.Errorf("personal disassemble truncated: have %d need %d", len(p), need)
	}
	items := make([]DisjointItem, 0, count)
	seen := make(map[uint16]bool, count)
	for i := 0; i < count; i++ {
		off := 4 + i*6
		slot := binary.LittleEndian.Uint16(p[off : off+2])
		tpl := binary.LittleEndian.Uint32(p[off+2 : off+6])
		if space == 0 && slot == 0 {
			return req, fmt.Errorf("slot 0 is reserved")
		}
		if tpl == 0 || seen[slot] {
			return req, fmt.Errorf("invalid or duplicate slot %d template %d", slot, tpl)
		}
		seen[slot] = true
		items = append(items, DisjointItem{Slot: slot, Template: tpl})
	}
	return PersonalDisassembleRequest{OwnerWireID: owner, Space: space, Items: items}, nil
}

type PersonalEnchantRequest struct {
	OwnerWireID uint16
	Param       uint32
	TargetSpace byte
	TargetSlot  uint16
	CardSpace   byte
	CardSlot    uint16
}

// DecodePersonalEnchant parses CMD 593 (0x251, sender 0x143281880):
//
//	u16 ownerWireID, u32 param, u8 itemCount(2), u8 targetSpace, u16 targetSlot, u8 cardSpace, u16 cardSlot.
func DecodePersonalEnchant(p []byte) (PersonalEnchantRequest, error) {
	var req PersonalEnchantRequest
	if len(p) < 13 {
		return req, fmt.Errorf("personal enchant request truncated (%d bytes)", len(p))
	}
	req.OwnerWireID = binary.LittleEndian.Uint16(p[0:2])
	req.Param = binary.LittleEndian.Uint32(p[2:6])
	if req.OwnerWireID == 0 || req.OwnerWireID == 0xffff {
		return req, fmt.Errorf("invalid enchanter owner id %d", req.OwnerWireID)
	}
	req.TargetSpace = p[7]
	req.TargetSlot = binary.LittleEndian.Uint16(p[8:10])
	req.CardSpace = p[10]
	req.CardSlot = binary.LittleEndian.Uint16(p[11:13])
	if (req.TargetSpace != 0 && req.TargetSpace != 3) || req.CardSpace != 0 {
		return req, fmt.Errorf("unsupported personal enchant spaces %d/%d", req.TargetSpace, req.CardSpace)
	}
	return req, nil
}

type ExpertJobActionRequest struct {
	Slot      uint16
	ItemIndex uint32
	Flag      byte
}

// DecodeExpertJobAction parses CMD 237 (0x0ed, sender 0x143907205/0x143985166):
//
//	u16 slot, u32 itemIndex, u8 flag (+ optional trailing fields/padding).
func DecodeExpertJobAction(p []byte) (ExpertJobActionRequest, error) {
	var req ExpertJobActionRequest
	if len(p) < 7 {
		return req, fmt.Errorf("expert job action request truncated (%d bytes)", len(p))
	}
	req.Slot = binary.LittleEndian.Uint16(p[0:2])
	req.ItemIndex = binary.LittleEndian.Uint32(p[2:6])
	req.Flag = p[6]
	return req, nil
}

// PersonalShopOpenSuccess encodes ACK 590 (0x24e, handler 0x1434a3930): u8(1).
func PersonalShopOpenSuccess() []byte { return []byte{1} }

// PersonalShopEnterDisassemblerSuccess encodes ACK 591 (0x24f, handler 0x1434a83af):
//
//	u8(1), u8(0), u8(shopLevel), u32(fee), u32(endurance).
func PersonalShopEnterDisassemblerSuccess(shopLevel byte, fee, endurance uint32) []byte {
	return add32(add32([]byte{1, PersonalShopTypeDisassembler, shopLevel}, fee), endurance)
}

// PersonalShopEnterEnchanterSuccess encodes ACK 591 (0x24f, handler 0x1434a8116):
//
//	u8(1), u8(3), u16(ownerWireID), u32(endurance).
func PersonalShopEnterEnchanterSuccess(ownerWireID uint16, endurance uint32) []byte {
	return add32(add16([]byte{1, PersonalShopTypeEnchanter}, ownerWireID), endurance)
}

// PersonalDisassembleSuccess encodes ACK 235 (0x0eb, handler 0x1434baa40):
//
//	u8(1), u8(slotCount), slots*u16, u8(space), u16(ownerWireID),
//	u8(rewardCount), rewards*(u16 slot, u32 template, u32 delta),
//	u32(newUserGold), u32(newShopEndurance).
func PersonalDisassembleSuccess(slots []uint16, space byte, ownerWireID uint16, rewards []DisjointReward, newUserGold, newShopEndurance uint32) []byte {
	ns := len(slots)
	if ns > 255 {
		ns = 255
	}
	nr := len(rewards)
	if nr > 255 {
		nr = 255
	}
	p := make([]byte, 0, 14+ns*2+nr*10)
	p = append(p, 1, byte(ns))
	for i := 0; i < ns; i++ {
		p = add16(p, slots[i])
	}
	p = append(p, space)
	p = add16(p, ownerWireID)
	p = append(p, byte(nr))
	for i := 0; i < nr; i++ {
		p = add16(p, rewards[i].Slot)
		p = add32(p, rewards[i].Template)
		p = add32(p, rewards[i].Count)
	}
	p = add32(p, newUserGold)
	p = add32(p, newShopEndurance)
	return p
}

// PersonalEnchantSuccess encodes ACK 593 (0x251, handler 0x1434cb810):
//
//	u8(1), u8(succeeded), u32(cardID), u8(space), u32(endurance), u32(fee), u32(ownerGold).
func PersonalEnchantSuccess(succeeded bool, cardID uint32, space byte, endurance, fee, ownerGold uint32) []byte {
	ok := byte(0)
	if succeeded {
		ok = 1
	}
	p := []byte{1, ok}
	p = add32(p, cardID)
	p = append(p, space)
	p = add32(p, endurance)
	p = add32(p, fee)
	p = add32(p, ownerGold)
	return p
}

// ExpertJobActionSuccess encodes ACK 237 (0x0ed, handler 0x1434c5170):
//
//	u8(1), u16(slot), u32(itemIndex), u8(job).
func ExpertJobActionSuccess(slot uint16, itemIndex uint32, job byte) []byte {
	p := add16([]byte{1}, slot)
	p = add32(p, itemIndex)
	return append(p, job)
}

func appendPersonalShopWireEntry(p []byte, shop PersonalShopWireInfo) []byte {
	p = append(p, shop.ShopType)
	p = add16(p, shop.OwnerWireID)
	// Client reads string length (u32) + bytes (0x144e6eec0) and reads level from word/byte[0] at [rbp-0x40].
	p = add32(p, 1)
	p = append(p, shop.ShopLevel)
	p = add32(p, shop.TownID)
	p = add32(p, shop.AreaID)
	p = add16(p, shop.X)
	p = add16(p, shop.Y)
	p = add32(p, shop.Fee)
	p = append(p, shop.SkinParam)
	if shop.ShopType == PersonalShopTypeEnchanter {
		rn := len(shop.Rarities)
		if rn > 255 {
			rn = 255
		}
		p = append(p, byte(rn))
		for i := 0; i < rn; i++ {
			p = append(p, shop.Rarities[i])
		}
	}
	return p
}

// NotiPersonalShopOpenedPayload encodes NOTI 525 (0x20d, handler 0x14351bdf0).
func NotiPersonalShopOpenedPayload(shop PersonalShopWireInfo) []byte {
	return appendPersonalShopWireEntry(nil, shop)
}

// NotiPersonalShopListPayload encodes NOTI 202 (0x0ca, handler 0x143529cc0).
func NotiPersonalShopListPayload(shops []PersonalShopWireInfo) []byte {
	n := len(shops)
	if n > 255 {
		n = 255
	}
	p := []byte{byte(n)}
	for i := 0; i < n; i++ {
		p = appendPersonalShopWireEntry(p, shops[i])
	}
	return p
}

// NotiPersonalShopClosedPayload encodes NOTI 526 (0x20e, handler 0x143229120).
func NotiPersonalShopClosedPayload(ownerWireID uint16) []byte {
	return add16(nil, ownerWireID)
}

// NotiPersonalShopOwnerUpdatePayload encodes NOTI 203 mode 1 (handler 0x143525bc8):
//
//	u8(1), u32(ownerNewGold), u32(newEndurance), u32(earnedGold).
func NotiPersonalShopOwnerUpdatePayload(ownerNewGold, newEndurance, earnedGold uint32) []byte {
	return add32(add32(add32([]byte{1}, ownerNewGold), newEndurance), earnedGold)
}

// NotiPersonalShopOwnerClosedPayload encodes NOTI 203 mode 0 (handler 0x143525cbe):
//
//	u8(0), u8(reason), u32(totalEarned). reason: 0x0a=endurance depleted, 0xbe=manual close.
func NotiPersonalShopOwnerClosedPayload(reason byte, totalEarned uint32) []byte {
	return add32([]byte{0, reason}, totalEarned)
}
