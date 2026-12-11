package main

import (
	"context"
	"fmt"
	"hash/fnv"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"dfolan/internal/catalog/pvf"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
)

const (
	auctionAIWorkerInterval = 30 * time.Second
	auctionAIBuyMinAgeSec   = 60
	auctionAIBuyMaxPricePct = 120
	auctionAICommissionBps  = 500
	auctionAIDepositBps     = 100
	auctionDefaultDurationS = 24 * 60 * 60
	auctionBotSellerCount   = 80
	auctionBotAccountID     = int64(-1)
	auctionBotSellerBaseID  = int64(-1001)
)

type auctionItemMeta struct {
	Template     uint32
	Tradeable    bool
	ItemKind     string // "stackable" or "equipment"
	Category     uint16
	SubSlot      string
	Durability   uint16
	Rarity       byte
	MinLevel     uint16
	BasePrice    uint32
	DefaultStack uint32
}

type auctionCatalogIndex struct {
	items map[uint32]auctionItemMeta
	lists map[uint16][]auctionItemMeta
}

type curatedStackableSpec struct {
	Category     uint16
	Rarity       byte
	BasePrice    uint32
	Stack        uint32
	MinBotOffers int
}

var curatedAuctionStackables = map[uint32]curatedStackableSpec{
	// Real US100 Cube Fragments & High-Tier Cubes ([free])
	3037: {14000, 1, 80, 1000, 3},  // 无色小晶块 (Clear Cube Fragment)
	3033: {14000, 1, 120, 500, 2},  // 黑色小晶块 (Black Cube Fragment)
	3034: {14000, 1, 120, 500, 2},  // 白色小晶块 (White Cube Fragment)
	3035: {14000, 1, 150, 500, 2},  // 红色小晶块 (Red Cube Fragment)
	3036: {14000, 1, 120, 500, 2},  // 蓝色小晶块 (Blue Cube Fragment)
	3262: {14000, 2, 650, 200, 2},  // 金色小晶块 (Gold Cube Fragment)
	3038: {14000, 1, 12000, 20, 1}, // 黑色大晶体
	3039: {14000, 1, 12000, 20, 1}, // 白色大晶体
	3040: {14000, 1, 15000, 20, 1}, // 红色大晶体
	3041: {14000, 1, 12000, 20, 1}, // 蓝色大晶体
	3042: {14000, 1, 8000, 30, 1},  // 无色大晶体

	// Lv.100 Core Tradeable Materials ([free])
	10312876: {14000, 1, 6500, 50, 2},  // 堇青石 (Aiolite)
	10312873: {14000, 3, 48000, 10, 2}, // 时间结晶 (Time Crystal)
	3242:     {14000, 2, 95000, 10, 2}, // 矛盾的结晶体 (Crystallized Chaos)
	3243:     {14000, 2, 14000, 20, 1}, // 强烈之痕迹
	3244:     {14000, 2, 180000, 5, 1}, // 浓缩的纯洁之骸
	3332:     {14000, 2, 1800, 50, 1},  // 无尽的永恒
	3341:     {14000, 2, 2400, 50, 1},  // 魔刹石
	10161610: {14000, 2, 1200, 50, 1},  // 诞生之芽
	10099829: {14000, 1, 2800, 30, 1},  // 数据芯片

	// Classic Baseline Materials ([free])
	3019: {14000, 1, 320, 50, 1}, // 紫玛瑙
	3020: {14000, 1, 340, 50, 1}, // 黑曜石
	3021: {14000, 1, 360, 50, 1}, // 血滴石
	3022: {14000, 1, 350, 50, 1}, // 海蓝宝石
	3023: {14000, 1, 420, 50, 1}, // 金刚石
	3027: {14000, 1, 480, 40, 1}, // 生锈的铁片
	3028: {14000, 1, 480, 40, 1}, // 破旧的皮革
	3030: {14000, 1, 520, 40, 1}, // 碎布片
	3031: {14000, 1, 560, 40, 1}, // 银锭
	3032: {14000, 1, 620, 30, 1}, // 法罗湾的珍珠
	3043: {14000, 1, 580, 30, 1}, // 黑莲
	3044: {14000, 1, 640, 30, 1}, // 星彩石
	3045: {14000, 1, 660, 30, 1}, // 耀眼星彩石
	3046: {14000, 1, 680, 30, 1},
	3047: {14000, 1, 700, 30, 1},
	3048: {14000, 1, 720, 30, 1},
	3049: {14000, 0, 550, 40, 1},  // 胶水
	3166: {14000, 2, 220, 80, 2},  // 下级元素结晶
	3167: {14000, 3, 950, 30, 1},  // 上级元素结晶
	3300: {14000, 2, 1200, 20, 1}, // 虚空魔石碎片
	3301: {14000, 1, 1800, 20, 1}, // 红色钻石

	// Profession Materials (Category 17000)
	3227:    {17000, 1, 1600, 20, 1}, // 魔力溶解剂
	2610001: {17000, 1, 1400, 15, 1},
	2610002: {17000, 1, 1600, 15, 1},
	2610003: {17000, 1, 1800, 15, 1},
	2610004: {17000, 1, 2000, 15, 1},
	2610005: {17000, 1, 2200, 15, 1},
	2610006: {17000, 1, 2400, 15, 1},
	2610007: {17000, 1, 2600, 15, 1},
	2610008: {17000, 1, 2800, 15, 1},
	2610009: {17000, 1, 3000, 15, 1},
	2610010: {17000, 1, 3200, 15, 1},
	2610015: {17000, 1, 2500, 15, 1},
	2610018: {17000, 1, 2700, 15, 1},
	2610020: {17000, 1, 2900, 15, 1},
	2610024: {17000, 1, 2200, 15, 1}, // 生命之息
	2610027: {17000, 1, 2400, 15, 1}, // 黄金粉末
	2610029: {17000, 1, 2600, 15, 1},
	2610030: {17000, 1, 2800, 15, 1},
	2610031: {17000, 1, 2100, 15, 1}, // 初级蛋白油
	2610042: {17000, 1, 3200, 10, 1}, // 平凡的冒险家灵魂

	// Classic & High-Demand Consumables / Elixirs / Dolls (Category 13000)
	2600000:  {13000, 1, 2400, 15, 1},
	2600001:  {13000, 1, 2600, 15, 1},
	2600002:  {13000, 1, 3200, 10, 1},
	2600003:  {13000, 1, 3200, 10, 1},
	2600008:  {13000, 2, 4800, 15, 1}, // 诺顿大师HP
	2600009:  {13000, 2, 4800, 15, 1}, // 大师MP
	2600010:  {13000, 2, 5500, 10, 1}, // 和平的呐喊
	2600011:  {13000, 2, 9500, 10, 1}, // 强化命运硬币
	2600018:  {13000, 2, 11000, 5, 1}, // 财宝猎人药水
	2600020:  {13000, 2, 12000, 5, 2}, // 神圣祝福药水
	2600022:  {13000, 2, 9800, 5, 1},  // 霸体护甲药水
	2600023:  {13000, 2, 6800, 10, 1}, // 天堂HP
	2600024:  {13000, 2, 6800, 10, 1}, // 天堂MP
	2600027:  {13000, 2, 14000, 5, 1}, // 神灵庇佑
	2600028:  {13000, 2, 9200, 10, 1}, // 天堂痊愈
	2600030:  {13000, 2, 18000, 3, 1}, // APC人偶
	2600032:  {13000, 2, 22000, 3, 1},
	2600035:  {13000, 2, 25000, 3, 1},
	2600038:  {13000, 2, 28000, 3, 1},
	2600561:  {13000, 2, 8500, 10, 2},  // 顶级力量灵药
	2600562:  {13000, 2, 8500, 10, 2},  // 顶级智力灵药
	2600656:  {13000, 1, 9500, 10, 2},  // 斗神之吼秘药
	10309050: {13000, 4, 120000, 1, 2}, // 灵魂之源礼盒 (1个)
	1005:     {13000, 0, 320, 20, 1},
	1006:     {13000, 0, 480, 20, 1},
	1007:     {13000, 0, 400, 20, 1},
	1008:     {13000, 0, 320, 20, 1},
	1009:     {13000, 0, 350, 20, 1},
	1010:     {13000, 0, 350, 20, 1},
	1016:     {13000, 1, 1400, 15, 1}, // 锐眼药剂
	1017:     {13000, 1, 1200, 15, 1}, // 火蜥蜴药水
	1018:     {13000, 1, 1200, 15, 1}, // 雪杰克药水
	1019:     {13000, 1, 1800, 15, 1}, // 小世界仪
	1107:     {13000, 1, 450, 20, 1},  // 入门HP药剂
	1111:     {13000, 1, 2800, 15, 1}, // 达人HP药剂
	1113:     {13000, 1, 450, 20, 1},  // 入门MP药剂
	1117:     {13000, 1, 2800, 15, 1}, // 达人MP药剂
	6001:     {13000, 0, 520, 20, 1},  // 飞盘
	6002:     {13000, 0, 220, 30, 1},  // 回旋镖
	6003:     {13000, 0, 80, 50, 1},   // 石头
	6004:     {13000, 0, 180, 30, 1},  // 天空树果实
	6005:     {13000, 0, 480, 20, 1},  // 燃烧瓶
	6006:     {13000, 0, 190, 30, 1},  // 砂砾

	// Enchant Cards & Beads (Category 15000)
	3600:    {15000, 3, 180000, 1, 1}, // 光之城主赛格哈特 卡片
	3601:    {15000, 3, 220000, 1, 1}, // 长脚罗特斯 卡片
	3602:    {15000, 2, 110000, 1, 1}, // 冰龙斯皮兹 卡片
	3603:    {15000, 2, 95000, 1, 1},
	3604:    {15000, 2, 125000, 1, 1},
	3605:    {15000, 2, 140000, 1, 1},
	3606:    {15000, 2, 160000, 1, 1},
	3607:    {15000, 2, 150000, 1, 1},
	3608:    {15000, 2, 170000, 1, 1},
	3609:    {15000, 2, 190000, 1, 1},
	3619:    {15000, 0, 25000, 1, 1}, // 青哥布林 卡片
	3637:    {15000, 2, 130000, 1, 1},
	3664:    {15000, 2, 165000, 1, 1},
	3665:    {15000, 2, 175000, 1, 1},
	3668:    {15000, 2, 210000, 1, 1},
	3670:    {15000, 2, 230000, 1, 1},
	3672:    {15000, 2, 240000, 1, 1},
	3682:    {15000, 3, 450000, 1, 1}, // 魔剑阿波菲斯 卡片
	2600294: {15000, 2, 180000, 1, 1}, // 附魔宝珠
	2600295: {15000, 2, 190000, 1, 1},
	2600296: {15000, 2, 200000, 1, 1},
	2600297: {15000, 2, 220000, 1, 1},
	2600300: {15000, 3, 320000, 1, 1},
	2600351: {15000, 2, 210000, 1, 1},
	2600355: {15000, 2, 240000, 1, 1},
	2600360: {15000, 3, 350000, 1, 1},

	// Avatar Emblems (Category 33000)
	2500005: {33000, 1, 35000, 1, 1},
	2500006: {33000, 1, 35000, 1, 1},
	2500018: {33000, 2, 160000, 1, 1}, // 华丽的红色徽章 [力量]
	2500020: {33000, 2, 160000, 1, 1},
	2500022: {33000, 2, 140000, 1, 1},
	2500031: {33000, 3, 850000, 1, 1}, // 灿烂的红色徽章 [力量]
	2500034: {33000, 3, 850000, 1, 1}, // 灿烂的红色徽章 [智力]
	2510000: {33000, 1, 32000, 1, 1},
	2510002: {33000, 1, 32000, 1, 1},
	2510004: {33000, 2, 120000, 1, 1},
	2510044: {33000, 3, 620000, 1, 1}, // 灿烂的黄色徽章 [攻击速度]
	2520000: {33000, 1, 32000, 1, 1},
	2520002: {33000, 1, 32000, 1, 1},
	2520005: {33000, 2, 130000, 1, 1},
	2520035: {33000, 3, 540000, 1, 1}, // 灿烂的绿色徽章 [物理暴击]
	2530000: {33000, 1, 32000, 1, 1},
	2530003: {33000, 2, 110000, 1, 1},
	2530006: {33000, 2, 130000, 1, 1},
	2540000: {33000, 3, 450000, 1, 1}, // 白金徽章
	2540003: {33000, 3, 480000, 1, 1},
	2540006: {33000, 3, 520000, 1, 1},
}

type curatedEquipmentSpec struct {
	Category     uint16
	Rarity       byte
	BasePrice    uint32
	MinBotOffers int
}

// PVF-verified [sealing] Titles for Category 31000.
var curatedAuctionEquipment = map[uint32]curatedEquipmentSpec{
	500330549: {31000, 2, 450000, 1}, // 明彻之悟
	500330548: {31000, 2, 520000, 1}, // 先驱者的觉悟 - 凯丽
	500330547: {31000, 2, 480000, 1}, // 先驱者的觉悟 - 风振
	500330546: {31000, 2, 500000, 1}, // 先驱者的觉悟 - 西岚
	500330545: {31000, 2, 420000, 1}, // 先驱者的觉悟 - 土罐
	501330000: {31000, 2, 680000, 1}, // 暖色蝴蝶造访
	501330001: {31000, 2, 690000, 1},
	501330003: {31000, 2, 710000, 1},
	501330006: {31000, 2, 740000, 1},
	501330009: {31000, 2, 720000, 1}, // 闪耀蝴蝶访问
	501330012: {31000, 2, 730000, 1},
	501330015: {31000, 2, 760000, 1},
	501330018: {31000, 2, 700000, 1}, // 暗色蝴蝶的造访
	501330021: {31000, 2, 720000, 1},
	501330024: {31000, 2, 750000, 1},
	501330027: {31000, 2, 690000, 1}, // 可爱蝴蝶的造访
	26002:     {31000, 2, 320000, 1}, // 温暖的心
	26003:     {31000, 2, 340000, 1}, // 皇女的护卫
	26007:     {31000, 2, 380000, 1}, // 卫冕冠军
	26008:     {31000, 2, 360000, 1}, // 阿拉德的注视者
	26014:     {31000, 2, 410000, 1}, // 领悟者
}

func isAuctionAttachTradeable(attach string) bool {
	switch attach {
	case "[free]", "[sealing]", "[sealing trade]":
		return true
	default:
		return false
	}
}

func curatedMinBotOffers(tmpl uint32) int {
	if spec, ok := curatedAuctionStackables[tmpl]; ok {
		return spec.MinBotOffers
	}
	if spec, ok := curatedAuctionEquipment[tmpl]; ok {
		return spec.MinBotOffers
	}
	return 0
}

func scriptCellText(cells []pvf.Token, section string) string {
	for i, c := range cells {
		if c.Type == 3 && c.Text == section && i+1 < len(cells) {
			return cells[i+1].Text
		}
	}
	return ""
}

func scriptCellInt(cells []pvf.Token, section string) (int32, bool) {
	for i, c := range cells {
		if c.Type == 3 && c.Text == section && i+1 < len(cells) {
			if cells[i+1].Type == 0 {
				return cells[i+1].Value, true
			}
		}
	}
	return 0, false
}

func fieldText(fields map[string][]pvf.Token, key string) string {
	vals := fields[key]
	if len(vals) == 0 {
		return ""
	}
	return vals[0].Text
}

func fieldInt(fields map[string][]pvf.Token, key string) (int32, bool) {
	vals := fields[key]
	if len(vals) == 0 || vals[0].Type != 0 {
		return 0, false
	}
	return vals[0].Value, true
}

func stackableCategory(stackType string) (uint16, bool) {
	switch stackType {
	case "[material]", "[material instant item]":
		return 14000, true
	case "[material expert job]", "[unlimited town and dungeon]":
		return 17000, true
	case "[avatar emblem]":
		return 33000, true
	case "[enchant waste]", "[monster tarot card]":
		return 15000, true
	case "[quest]", "[quest receive]":
		return 0, false
	default:
		if stackType == "" {
			return 0, false
		}
		return 13000, true
	}
}

func equipmentCategory(equipType string) (uint16, bool) {
	switch equipType {
	case "[weapon]":
		return 10000, true
	case "[coat]", "[pants]", "[shoulder]", "[waist]", "[shoes]":
		return 11000, true
	case "[ring]", "[amulet]", "[wrist]":
		return 12000, true
	case "[support]", "[magic stone]", "[earring]":
		return 12500, true
	case "[title name]":
		return 31000, true
	default:
		return 0, false
	}
}

func auctionCategoryTop(code uint16) uint16 {
	switch {
	case code == 0 || code == protocol.AuctionCategoryAll || code == 1024:
		return 0
	case code >= 10000 && code < 11000:
		return 10000
	case code >= 11000 && code < 12000:
		return 11000
	case code >= 12000 && code < 12500:
		return 12000
	case code >= 12500 && code < 13000:
		return 12500
	case code >= 13000 && code < 14000:
		return 13000
	case code >= 14000 && code < 15000:
		return 14000
	case code >= 15000 && code < 17000:
		return 15000
	case code >= 17000 && code < 30000:
		return 17000
	case code >= 30000 && code < 31000:
		return 30000
	case code >= 31000 && code < 32000:
		return 31000
	case code >= 32000 && code < 33000:
		return 32000
	case code >= 33000 && code < 35000:
		return 33000
	case code >= 35000 && code < 36000:
		return 35000
	case code >= 36000 && code < 37000:
		return 36000
	default:
		return code
	}
}

func auctionCategoryMatches(offerCat uint16, queryCat uint16) bool {
	topQuery := auctionCategoryTop(queryCat)
	if topQuery == 0 {
		return true
	}
	return auctionCategoryTop(offerCat) == topQuery
}

func buildAuctionCatalogIndex(lootSvc *loot.Service, eqCat *inventory.EquipmentCatalog) *auctionCatalogIndex {
	idx := &auctionCatalogIndex{
		items: make(map[uint32]auctionItemMeta),
		lists: make(map[uint16][]auctionItemMeta),
	}

	// 1. Always register verified curated stackables & sealed titles.
	for id, spec := range curatedAuctionStackables {
		meta := auctionItemMeta{
			Template:     id,
			Tradeable:    true,
			ItemKind:     "stackable",
			Category:     spec.Category,
			Rarity:       spec.Rarity,
			BasePrice:    spec.BasePrice,
			DefaultStack: spec.Stack,
		}
		idx.items[id] = meta
	}
	for id, spec := range curatedAuctionEquipment {
		idx.items[id] = auctionItemMeta{
			Template:     id,
			Tradeable:    true,
			ItemKind:     "equipment",
			Category:     spec.Category,
			Durability:   35,
			Rarity:       spec.Rarity,
			MinLevel:     1,
			BasePrice:    spec.BasePrice,
			DefaultStack: 1,
		}
	}

	// 2. Index tradeable stackables from LootCatalog.
	if lootSvc != nil {
		for id, it := range lootSvc.Catalog.Items {
			// Account Souls are account-bound and never tradeable on Auction Hall.
			if inventory.IsAccountCubeOrSoul(id) && !inventory.IsCubeFragment(id) {
				continue
			}
			cat, ok := stackableCategory(it.StackableType)
			if !ok {
				continue
			}
			attach := scriptCellText(it.Script.Cells, "[attach type]")
			_, isCurated := curatedAuctionStackables[id]
			defaultAttachTradeable := attach == "" &&
				(it.StackableType == "[avatar emblem]" || it.StackableType == "[monster tarot card]" || it.StackableType == "[material expert job]")
			tradeable := isCurated || townAuctionMaterial(id) || isAuctionAttachTradeable(attach) || defaultAttachTradeable
			rarity := it.Rarity
			if r, rok := scriptCellInt(it.Script.Cells, "[rarity]"); rok && r >= 0 {
				rarity = r
			}
			price := uint32(0)
			if p, pok := scriptCellInt(it.Script.Cells, "[price]"); pok && p > 0 {
				price = uint32(p)
			}
			if cur, exists := curatedAuctionStackables[id]; exists {
				tradeable = true
				price = cur.BasePrice
				cat = cur.Category
				rarity = int32(cur.Rarity)
			} else if price == 0 {
				price = uint32(350 + int(rarity)*600)
			} else {
				price = price*2 + uint32(rarity)*250
			}
			if price < 50 {
				price = 50
			}
			defStack := uint32(10)
			if it.StackLimit > 0 && it.StackLimit < defStack {
				defStack = it.StackLimit
			}
			if cur, exists := curatedAuctionStackables[id]; exists {
				defStack = cur.Stack
			}
			meta := auctionItemMeta{
				Template:     id,
				Tradeable:    tradeable,
				ItemKind:     "stackable",
				Category:     cat,
				Rarity:       byte(clampInt(int(rarity), 0, 10)),
				BasePrice:    price,
				DefaultStack: defStack,
			}
			idx.items[id] = meta
		}
	}

	// 3. Index tradeable equipment from EquipmentCatalog ([free] / [sealing] / [sealing trade]).
	if eqCat != nil {
		for _, row := range eqCat.Rows {
			if row.ID == 0 || len(row.Fields) == 0 {
				continue
			}
			if _, isCuratedEq := curatedAuctionEquipment[row.ID]; isCuratedEq {
				continue
			}
			lowerPath := strings.ToLower(row.Path)
			if strings.Contains(lowerPath, "dummy") || strings.Contains(lowerPath, "pvp") ||
				strings.Contains(lowerPath, "jumping") || strings.Contains(lowerPath, "trial") ||
				strings.Contains(lowerPath, "temp") {
				continue
			}
			attach := fieldText(row.Fields, "[attach type]")
			if !isAuctionAttachTradeable(attach) {
				continue
			}
			eqType := fieldText(row.Fields, "[equipment type]")
			cat, ok := equipmentCategory(eqType)
			if !ok {
				continue
			}
			lv := int32(1)
			if v, vok := fieldInt(row.Fields, "[minimum level]"); vok && v > 0 {
				lv = v
			}
			if lv > 105 {
				continue
			}
			rar := int32(0)
			if v, vok := fieldInt(row.Fields, "[rarity]"); vok && v >= 0 {
				rar = v
			}
			dur := uint16(35)
			if v, vok := fieldInt(row.Fields, "[durability]"); vok && v > 0 && v <= math.MaxUint16 {
				dur = uint16(v)
			}
			base := uint32(15000 + int(lv)*1200 + int(rar)*35000)
			if p, pok := fieldInt(row.Fields, "[price]"); pok && p > 0 {
				derived := uint32(p) * (2 + uint32(rar))
				if derived > base {
					base = derived
				}
			}
			if cat == 31000 { // Title
				base = uint32(180000 + int(rar)*250000)
			}
			meta := auctionItemMeta{
				Template:     row.ID,
				Tradeable:    true,
				ItemKind:     "equipment",
				Category:     cat,
				SubSlot:      auctionEquipmentSubSlot(eqType, lowerPath),
				Durability:   dur,
				Rarity:       byte(clampInt(int(rar), 0, 10)),
				MinLevel:     uint16(lv),
				BasePrice:    base,
				DefaultStack: 1,
			}
			idx.items[row.ID] = meta
		}
	}

	// Build stratified per-category lists so all equipment subslots and level tiers (>= Lv.10) appear.
	for _, meta := range idx.items {
		if !meta.Tradeable {
			continue
		}
		if meta.ItemKind == "equipment" && meta.MinLevel < 10 && meta.Category != 31000 {
			continue
		}
		idx.lists[meta.Category] = append(idx.lists[meta.Category], meta)
	}
	for cat, rows := range idx.lists {
		sort.Slice(rows, func(i, j int) bool {
			// Curated items & higher-level/rarity items first with stable ID tie-breaker.
			_, ci := curatedAuctionStackables[rows[i].Template]
			_, cj := curatedAuctionStackables[rows[j].Template]
			if ci != cj {
				return ci
			}
			if rows[i].MinLevel != rows[j].MinLevel {
				return rows[i].MinLevel > rows[j].MinLevel
			}
			if rows[i].Rarity != rows[j].Rarity {
				return rows[i].Rarity > rows[j].Rarity
			}
			return rows[i].Template < rows[j].Template
		})
		if cat == 10000 || cat == 11000 || cat == 12000 || cat == 12500 {
			rows = stratifyEquipmentPool(rows)
		}
		idx.lists[cat] = rows
	}
	return idx
}

func auctionEquipmentSubSlot(eqType, lowerPath string) string {
	if eqType == "[weapon]" {
		if idx := strings.Index(lowerPath, "/weapon/"); idx >= 0 {
			rest := lowerPath[idx+len("/weapon/"):]
			if slash := strings.IndexByte(rest, '/'); slash > 0 {
				return rest[:slash]
			}
		}
	}
	return eqType
}

func auctionLevelTier(lv uint16) int {
	switch {
	case lv < 30:
		return 0
	case lv < 50:
		return 1
	case lv < 70:
		return 2
	case lv < 90:
		return 3
	default:
		return 4
	}
}

func stratifyEquipmentPool(rows []auctionItemMeta) []auctionItemMeta {
	if len(rows) <= 1 {
		return rows
	}
	buckets := make(map[string][]auctionItemMeta)
	keys := make([]string, 0, 16)
	for _, r := range rows {
		k := fmt.Sprintf("%s:%d", r.SubSlot, auctionLevelTier(r.MinLevel))
		if _, ok := buckets[k]; !ok {
			keys = append(keys, k)
		}
		buckets[k] = append(buckets[k], r)
	}
	sort.Strings(keys)
	out := make([]auctionItemMeta, 0, len(rows))
	for len(out) < len(rows) {
		progressed := false
		for _, k := range keys {
			b := buckets[k]
			if len(b) == 0 {
				continue
			}
			out = append(out, b[0])
			buckets[k] = b[1:]
			progressed = true
		}
		if !progressed {
			break
		}
	}
	return out
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (idx *auctionCatalogIndex) Lookup(template uint32) (auctionItemMeta, bool) {
	if idx == nil {
		return auctionItemMeta{}, false
	}
	m, ok := idx.items[template]
	return m, ok
}

func (idx *auctionCatalogIndex) IsTradeable(template uint32) bool {
	if template == 0 || (inventory.IsAccountCubeOrSoul(template) && !inventory.IsCubeFragment(template)) {
		return false
	}
	m, ok := idx.Lookup(template)
	return ok && m.Tradeable
}

// townAuctionAIMarket runs background AI dummy sellers and buyers that maintain
// a diverse, rule-compliant Town Auction inventory without inflating player wallets.
type townAuctionAIMarket struct {
	mu          sync.Mutex
	store       *storage.Store
	catalog     *auctionCatalogIndex
	rules       storage.TownAuctionRules
	sellerNames []string
	seeded      bool
}

func newTownAuctionAIMarket(store *storage.Store, lootSvc *loot.Service, eqCat *inventory.EquipmentCatalog) *townAuctionAIMarket {
	return &townAuctionAIMarket{
		store:   store,
		catalog: buildAuctionCatalogIndex(lootSvc, eqCat),
		rules: storage.TownAuctionRules{
			CommissionBps: auctionAICommissionBps,
			DepositBps:    auctionAIDepositBps,
			DurationSec:   auctionDefaultDurationS,
			SellerLimit:   storage.TownAuctionSellerLimit,
		},
		sellerNames: generateRandomAINames(time.Now().UnixNano(), auctionBotSellerCount),
	}
}

func (m *townAuctionAIMarket) sellerName(idx int) string {
	if idx < 0 {
		idx = -idx
	}
	if m != nil && len(m.sellerNames) > 0 {
		return m.sellerNames[idx%len(m.sellerNames)]
	}
	return aiBotMerchantName(idx)
}

func aiBotPrice(base uint32, botSlot int, tmpl uint32, salt int64) uint32 {
	if base < 10 {
		base = 10
	}
	h := fnv.New32a()
	var buf [12]byte
	buf[0], buf[1], buf[2], buf[3] = byte(tmpl), byte(tmpl>>8), byte(tmpl>>16), byte(tmpl>>24)
	buf[4] = byte(botSlot)
	buf[5], buf[6], buf[7], buf[8] = byte(salt), byte(salt>>8), byte(salt>>16), byte(salt>>24)
	_, _ = h.Write(buf[:9])
	// Offset between -10% and +12%
	pct := int(h.Sum32()%23) - 10
	p := int64(base) * int64(100+pct) / 100
	if p < 10 {
		p = 10
	}
	if p > math.MaxInt32/200 {
		p = int64(base)
	}
	// Round nicely to 10g for prices >= 500
	if p >= 500 {
		p = (p / 10) * 10
	}
	return uint32(p)
}

func aiCategoryQuotaPlan() []struct {
	Category uint16
	Target   int
} {
	return []struct {
		Category uint16
		Target   int
	}{
		{14000, 75}, // Cubes & Materials
		{13000, 75}, // Consumables, Potions, Elixirs & Dolls
		{15000, 65}, // Enchant Cards & Beads
		{17000, 50}, // Profession Materials
		{33000, 55}, // Avatar Emblems
		{31000, 35}, // Titles
		{10000, 55}, // Weapons
		{11000, 50}, // Armor
		{12000, 30}, // Accessories
		{12500, 30}, // Special Equipment
	}
}

func (m *townAuctionAIMarket) baselineUnitPrice(ctx context.Context, tmpl uint32) uint32 {
	if ref, _, _, ok, err := m.store.AuctionPriceStats(ctx, tmpl); err == nil && ok && ref > 0 {
		return ref
	}
	if meta, ok := m.catalog.Lookup(tmpl); ok && meta.BasePrice > 0 {
		return meta.BasePrice
	}
	return 1000
}

func (m *townAuctionAIMarket) ensureSeededHistory(ctx context.Context, now int64) {
	if m.seeded || m.store == nil || m.catalog == nil {
		return
	}
	seed := make(map[uint32][]storage.AuctionHistoryEntry)
	addSeed := func(item auctionItemMeta, idx int) {
		if item.Template == 0 || !item.Tradeable {
			return
		}
		if _, exists := seed[item.Template]; exists {
			return
		}
		rows := make([]storage.AuctionHistoryEntry, 0, 6)
		for day := 5; day >= 0; day-- {
			unit := aiBotPrice(item.BasePrice, idx, item.Template, int64(day+1))
			vol := item.DefaultStack
			if vol == 0 {
				vol = 1
			}
			rows = append(rows, storage.AuctionHistoryEntry{
				Template:  item.Template,
				UnitPrice: unit,
				Count:     vol,
				SoldAt:    now - int64(day)*86400 - int64(idx)*317,
			})
		}
		seed[item.Template] = rows
	}
	for id := range curatedAuctionStackables {
		if meta, ok := m.catalog.Lookup(id); ok {
			addSeed(meta, int(id%97))
		}
	}
	for id := range curatedAuctionEquipment {
		if meta, ok := m.catalog.Lookup(id); ok {
			addSeed(meta, int(id%97))
		}
	}
	for _, qp := range aiCategoryQuotaPlan() {
		pool := m.catalog.lists[qp.Category]
		limit := 16
		if len(pool) < limit {
			limit = len(pool)
		}
		for i := 0; i < limit; i++ {
			addSeed(pool[i], i)
		}
	}
	_ = m.store.SeedAuctionTradeHistory(ctx, seed)
	m.seeded = true
}

func buildBotAuctionOffer(sellerID int64, botName string, chosen auctionItemMeta, variant int, nowSec, hourBucket int64) storage.TownAuctionOffer {
	var upgrade byte
	priceBase := chosen.BasePrice
	if (chosen.Category == 10000 || chosen.Category == 12500 || chosen.Category == 11000) && (variant%4 == 1) {
		upgrade = byte(5 + (variant % 8)) // +5 .. +12 enhancement variety
		priceBase += uint32(upgrade) * 25000
	}
	unitPrice := aiBotPrice(priceBase, int(-sellerID), chosen.Template, hourBucket+int64(variant))
	stackCount := chosen.DefaultStack
	if chosen.ItemKind == "equipment" || stackCount == 0 {
		stackCount = 1
	} else if variant%3 == 1 && stackCount >= 10 {
		stackCount = stackCount / 2
	} else if variant%5 == 2 && stackCount >= 100 {
		stackCount = stackCount / 5
	}
	for uint64(unitPrice)*uint64(stackCount) > math.MaxInt32/2 && stackCount > 1 {
		stackCount = stackCount / 2
	}
	stagger := int64((variant%12)+6) * 3600
	return storage.TownAuctionOffer{
		SellerAccount: auctionBotAccountID,
		Seller:        sellerID,
		IsBot:         true,
		BotName:       botName,
		Template:      chosen.Template,
		Category:      chosen.Category,
		ItemKind:      chosen.ItemKind,
		Count:         stackCount,
		UnitPrice:     unitPrice,
		Upgrade:       upgrade,
		Durability:    chosen.Durability,
		Rarity:        chosen.Rarity,
		MinLevel:      chosen.MinLevel,
		CreatedAt:     nowSec,
		ExpiresAt:     nowSec + stagger,
	}
}

// Tick advances the AI dummy market: expires old offers, cleans stale
// untradeable bot rows, lets AI buyers buy fairly priced player offers &
// rotate bot stock, guarantees curated staple supply, and fills category quotas.
func (m *townAuctionAIMarket) Tick(ctx context.Context, now time.Time) (int, error) {
	if m == nil || m.store == nil || m.catalog == nil {
		return 0, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	nowSec := now.Unix()
	if nowSec <= 0 {
		nowSec = time.Now().Unix()
	}

	m.ensureSeededHistory(ctx, nowSec)

	// 1. Expire old player and AI offers strictly per auction rules (24h).
	_, _, _ = m.store.ExpireTownAuctionOffers(ctx, nowSec)

	// 2. Inspect active offers, prune untradeable legacy bot offers, evaluate player offers.
	rawActive, err := m.store.ListAllActiveAuctionOffers(ctx, nowSec)
	if err != nil {
		return 0, err
	}

	botSellerCounts := make(map[int64]int, auctionBotSellerCount)
	botTemplates := make(map[uint32]int)
	catCounts := make(map[uint16]int)
	botOffers := make([]storage.TownAuctionOffer, 0, len(rawActive))
	playerBuys := 0
	totalOffers := 0

	for _, o := range rawActive {
		if o.IsBot {
			if !m.catalog.IsTradeable(o.Template) {
				if deleted, _ := m.store.DeleteTownAuctionBotOffer(ctx, o.ID); deleted {
					continue
				}
			}
			botSellerCounts[o.Seller]++
			botTemplates[o.Template]++
			catCounts[o.Category]++
			botOffers = append(botOffers, o)
			totalOffers++
			continue
		}
		totalOffers++
		if playerBuys >= 4 {
			continue
		}
		// AI buyer evaluates player offers at least 60s old (or 30s for deep bargains <= 85%)
		// priced up to <= 120% baseline. Overpriced offers remain until expiry.
		age := int64(auctionAIBuyMinAgeSec)
		if o.CreatedAt > 0 {
			age = nowSec - o.CreatedAt
		}
		ref := m.baselineUnitPrice(ctx, o.Template)
		isDeepBargain := uint64(o.UnitPrice)*100 <= uint64(ref)*85
		if age < auctionAIBuyMinAgeSec && !(isDeepBargain && age >= 30) {
			continue
		}
		maxAcceptable := uint64(ref) * auctionAIBuyMaxPricePct / 100
		if maxAcceptable == 0 {
			maxAcceptable = uint64(ref)
		}
		if uint64(o.UnitPrice) <= maxAcceptable {
			qty := o.Count
			if o.ItemKind != "equipment" && o.Count >= 20 {
				qty = o.Count / 2
			}
			if bought, _ := m.store.BuyPlayerOfferByBot(ctx, o.ID, qty, m.rules.CommissionBps, nowSec); bought {
				playerBuys++
				if qty == o.Count {
					totalOffers--
				}
			}
		}
	}

	// 3. Organic bot-to-bot turnover: occasionally buy oldest/cheapest mature bot offers
	// to generate dynamic reference pricing & keep inventory fresh.
	if len(botOffers) > 0 {
		candidates := make([]storage.TownAuctionOffer, 0, len(botOffers))
		for _, o := range botOffers {
			if o.CreatedAt > 0 && nowSec-o.CreatedAt >= 120 {
				candidates = append(candidates, o)
			}
		}
		sort.Slice(candidates, func(i, j int) bool {
			if candidates[i].CreatedAt != candidates[j].CreatedAt {
				return candidates[i].CreatedAt < candidates[j].CreatedAt
			}
			return candidates[i].ID < candidates[j].ID
		})
		trades := 0
		for i, o := range candidates {
			if trades >= 2 {
				break
			}
			buyerIdx := (i + 7) % auctionBotSellerCount
			buyerBotID := auctionBotSellerBaseID - int64(buyerIdx)
			if buyerBotID == o.Seller {
				buyerIdx = (buyerIdx + 1) % auctionBotSellerCount
				buyerBotID = auctionBotSellerBaseID - int64(buyerIdx)
			}
			qty := o.Count
			if o.ItemKind != "equipment" && o.Count >= 20 {
				qty = o.Count / 2
			}
			bought, rem, berr := m.store.BotBuyBotAuctionOffer(ctx, o.ID, buyerBotID, qty, nowSec)
			if berr == nil && bought {
				trades++
				if rem == 0 {
					botSellerCounts[o.Seller]--
					botTemplates[o.Template]--
					catCounts[o.Category]--
					totalOffers--
				}
			}
		}
	}

	var toAdd []storage.TownAuctionOffer
	botCursor := int(nowSec % auctionBotSellerCount)
	pickBot := func() (int64, string, bool) {
		for tried := 0; tried < auctionBotSellerCount; tried++ {
			idx := (botCursor + tried) % auctionBotSellerCount
			sellerID := auctionBotSellerBaseID - int64(idx)
			if botSellerCounts[sellerID] < storage.TownAuctionSellerLimit {
				botSellerCounts[sellerID]++
				botCursor = (idx + 1) % auctionBotSellerCount
				return sellerID, m.sellerName(idx), true
			}
		}
		return 0, "", false
	}

	pruneExcessBotOffer := func() bool {
		// Prefer pruning excess non-curated offers or over-duplicated templates (> 2).
		bestIdx := -1
		bestScore := -1
		for i, o := range botOffers {
			if o.ID == 0 {
				continue
			}
			minKeep := curatedMinBotOffers(o.Template)
			cnt := botTemplates[o.Template]
			if minKeep > 0 && cnt <= minKeep {
				continue
			}
			score := cnt * 10
			if minKeep == 0 {
				score += 100
			}
			if score > bestScore {
				bestScore = score
				bestIdx = i
			}
		}
		if bestIdx < 0 {
			return false
		}
		target := botOffers[bestIdx]
		deleted, err := m.store.DeleteTownAuctionBotOffer(ctx, target.ID)
		if err != nil || !deleted {
			return false
		}
		botOffers[bestIdx].ID = 0
		botSellerCounts[target.Seller]--
		botTemplates[target.Template]--
		catCounts[target.Category]--
		totalOffers--
		return true
	}

	hourBucket := nowSec / 3600

	// 4. Guarantee curated staple items (all 6 cubes, Lv.100 mats, potions, cards, emblems, titles)
	// are stocked even on pre-existing saturated DBs.
	curatedIDs := make([]uint32, 0, len(curatedAuctionStackables)+len(curatedAuctionEquipment))
	for id := range curatedAuctionStackables {
		curatedIDs = append(curatedIDs, id)
	}
	for id := range curatedAuctionEquipment {
		curatedIDs = append(curatedIDs, id)
	}
	sort.Slice(curatedIDs, func(i, j int) bool { return curatedIDs[i] < curatedIDs[j] })

	for _, id := range curatedIDs {
		needCount := curatedMinBotOffers(id)
		meta, ok := m.catalog.Lookup(id)
		if !ok || !meta.Tradeable || needCount <= 0 {
			continue
		}
		for botTemplates[id] < needCount {
			if totalOffers+len(toAdd) >= storage.TownAuctionMarketLimit-64 {
				if !pruneExcessBotOffer() {
					break
				}
			}
			sellerID, botName, picked := pickBot()
			if !picked {
				if !pruneExcessBotOffer() {
					break
				}
				sellerID, botName, picked = pickBot()
				if !picked {
					break
				}
			}
			variant := botTemplates[id] + int(id%7)
			toAdd = append(toAdd, buildBotAuctionOffer(sellerID, botName, meta, variant, nowSec, hourBucket))
			botTemplates[meta.Template]++
			catCounts[meta.Category]++
		}
	}

	// 5. Fill remaining category quotas while obeying 10-listing/bot and 512 global limits.
	for _, qp := range aiCategoryQuotaPlan() {
		pool := m.catalog.lists[qp.Category]
		if len(pool) == 0 {
			continue
		}
		need := qp.Target - catCounts[qp.Category]
		if need <= 0 {
			continue
		}
		for n := 0; n < need; n++ {
			if totalOffers+len(toAdd) >= storage.TownAuctionMarketLimit-64 {
				break
			}
			sellerID, botName, ok := pickBot()
			if !ok {
				break
			}
			startOffset := (catCounts[qp.Category] + n + int(hourBucket%97)) % len(pool)
			chosen := pool[startOffset]
			for step := 0; step < len(pool); step++ {
				cand := pool[(startOffset+step)%len(pool)]
				if botTemplates[cand.Template] < 2 {
					chosen = cand
					break
				}
			}
			toAdd = append(toAdd, buildBotAuctionOffer(sellerID, botName, chosen, n, nowSec, hourBucket))
			botTemplates[chosen.Template]++
			catCounts[qp.Category]++
		}
	}

	if len(toAdd) == 0 {
		return 0, nil
	}
	return m.store.PutBotAuctionOffers(ctx, toAdd)
}

func aiBotMerchantName(idx int) string {
	names := generateRandomAINames(1, auctionBotSellerCount)
	if len(names) == 0 {
		return "冒险家01"
	}
	if idx < 0 {
		idx = -idx
	}
	return names[idx%len(names)]
}

func startTownAuctionAIWorker(ctx context.Context, market *townAuctionAIMarket) {
	if market == nil {
		return
	}
	_, _ = market.Tick(ctx, time.Now())
	go func() {
		ticker := time.NewTicker(auctionAIWorkerInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				_, _ = market.Tick(ctx, now)
			}
		}
	}()
}
