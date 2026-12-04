package catalog

import (
	"fmt"
	"slices"
)

const (
	PixelMaterialVendorID   uint16 = 240
	PixelMaterialShopID     uint16 = 41
	PixelMaterialWindowType uint16 = 4
	PixelMaterialPrice      uint32 = 125
	PixelMaterialWalletSeed uint32 = 500
)

type PixelMaterialVendorSources struct {
	ShopIndex, NPCIndex, ItemIndex, Shop, NPC, Map ScriptRecord
	Items                                          [4]ScriptRecord
}

// PixelMaterialVendor admits only grade 0 of the archived town material
// seller, with no ending discount. Interaction position is supplied by
// the isolated scene, not inferred from an arbitrary wire request.
type PixelMaterialVendor struct{ verified bool }

func (s PixelMaterialVendor) Scope() (area, npc, shop uint16, x, y uint32, valid bool) {
	return 1000, PixelMaterialVendorID, PixelMaterialShopID, 7710, 4230, s.verified
}

func (s PixelMaterialVendor) Offers(item uint16) bool {
	return s.verified && item >= 2 && item <= 5
}

func ParsePixelMaterialVendor(src PixelMaterialVendorSources) (PixelMaterialVendor, error) {
	const npcPath = "npc/building/08_material_shop.evt"
	const shopPath = "shop/08_material_shop_lv1.evt"
	for _, v := range []struct {
		record    ScriptRecord
		path, sha string
	}{
		{src.ShopIndex, "shop.evt", "df0b8e1de551b3b4206912f79f1b80ec253c7c7afe3daa2f3207c4430db91018"},
		{src.NPCIndex, "npc.evt", "aa4d896db244ee99e76844747e133a5bc9422660c123e8eeef7f4af54ba5861b"},
		{src.ItemIndex, "item.evt", "9b34189beeb7b1b939c965bbebadd4e920f311844f88478a09fe23f23684f067"},
		{src.NPC, npcPath, "00b9ea63f3c906ec9df6c301fbad145bc529c07d70bd4e30d62bfbf68a90a457"},
		{src.Shop, shopPath, "11c58e1c9ff3d452c9501cc622e966ed86c93ba967296d0fe8654e1209cb0100"},
		{src.Map, "map.evt", "977eb5211ad2d06010dae5b06545b4dc64ada5f31aabe73f15e2d1ebc96baff5"},
	} {
		if v.record.Path != pixelEVT+v.path || v.record.SHA256 != v.sha {
			return PixelMaterialVendor{}, fmt.Errorf("unverified Pixel vendor source %s", v.path)
		}
	}
	indexed := func(s ScriptRecord, id uint32, name string) bool {
		rows, err := ParseIndex(sectionCells(s.Cells, "[data]"))
		return err == nil && slices.Contains(rows, IndexEntry{ID: id, Path: pixelEVT + name})
	}
	if !indexed(src.ShopIndex, uint32(PixelMaterialShopID), shopPath) || !indexed(src.NPCIndex, uint32(PixelMaterialVendorID), npcPath) {
		return PixelMaterialVendor{}, fmt.Errorf("unverified Pixel vendor index binding")
	}
	grades, err := miniGameBlocks(src.NPC.Cells, "grade")
	if err != nil || len(grades[0]) == 0 || grades[0][0].Type != 0 || grades[0][0].Value != 0 {
		return PixelMaterialVendor{}, fmt.Errorf("unverified Pixel vendor grade")
	}
	dialogue, err := miniGameNum(grades[0], "set dialogue")
	block, blockErr := miniGameBlocks(src.NPC.Cells, "dialogue")
	if blockErr != nil || len(block) != 1 {
		return PixelMaterialVendor{}, fmt.Errorf("unverified Pixel vendor dialogue block")
	}
	sub, err2 := miniGameBlocks(block[0], "define")
	if err != nil || dialogue != 0 || err2 != nil || len(sub[0]) == 0 || sub[0][0].Type != 0 || sub[0][0].Value != 0 {
		return PixelMaterialVendor{}, fmt.Errorf("unverified Pixel vendor dialogue")
	}
	window, err := miniGameNums(sub[0], "open window", 2)
	npcs, err2 := legacyRows(src.Map.Cells, "npc", 3)
	if err != nil || err2 != nil || !slices.Equal(window, []uint32{uint32(PixelMaterialWindowType), uint32(PixelMaterialShopID)}) {
		return PixelMaterialVendor{}, fmt.Errorf("unverified Pixel material vendor window or map")
	}
	placements := 0
	for _, row := range npcs {
		if row[2].Type != 0 || row[2].Value != int32(PixelMaterialVendorID) {
			continue
		}
		c, err := legacyInts(row)
		if err != nil || c[0] != 7710 || c[1] != 4230 {
			return PixelMaterialVendor{}, fmt.Errorf("unexpected Pixel material vendor position")
		}
		placements++
	}
	kind, err := miniGameText(src.Shop.Cells, "shop type")
	discount, err2 := miniGameNums(src.Shop.Cells, "discount ending", 2)
	forSale, err3 := legacyInts(sectionCells(src.Shop.Cells, "[sell info]"))
	if placements != 1 || err != nil || kind != "normal" || err2 != nil || !slices.Equal(discount, []uint32{11, 5}) ||
		err3 != nil || !slices.Equal(forSale, []uint32{2, 3, 4, 5}) {
		return PixelMaterialVendor{}, fmt.Errorf("unexpected Pixel stock material seller rules")
	}
	fingerprints := [...]string{
		"aa441e2ab9ef54656edda88c41c7671bd13aac94d5700c59d38f61d89227d21d",
		"5b256db589a6d674f095dcf8c9096a727c3aedfa93bf148e36263a28babc962f",
		"28a1657e06036143d06fdf790efb7f4bd616367172d81d4e20cb4e6de9ee3812",
		"af46068a2796d8c6be9c4b673d1200db0eb64a84f49a074e6883e31174dcadc8",
	}
	for i, item := range src.Items {
		path := fmt.Sprintf("item/material/%02d.evt", i+1)
		typ, e := miniGameText(item.Cells, "type")
		price, priceOK := lootInt(item.Cells, "[price]")
		limit, limitOK := lootInt(item.Cells, "[stack limit]")
		daily, dailyOK := lootInt(item.Cells, "[daily buy limit]")
		if e != nil || typ != "material" || !priceOK || price != int32(PixelMaterialPrice) ||
			!limitOK || limit != 9999 || !dailyOK || daily != -1 || item.Path != pixelEVT+path ||
			item.SHA256 != fingerprints[i] || !indexed(src.ItemIndex, uint32(i+2), path) {
			return PixelMaterialVendor{}, fmt.Errorf("unverified Pixel material %d", i+2)
		}
	}
	return PixelMaterialVendor{verified: true}, nil
}
