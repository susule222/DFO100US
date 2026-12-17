package main

import (
	"context"
	"encoding/json"
	"hash/fnv"
	"math"
	"math/rand"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dfolan/internal/catalog/pvf"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
)

const (
	auctionAIWorkerInterval = 15 * time.Second
	auctionAIBuyMinAgeSec   = 30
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
	// Real US100 Cube Fragments & High-Tier Cubes ([free]) -> US100 Category 13002 (Materials)
	3037: {13002, 1, 80, 1000, 3},  // 无色小晶块 (Clear Cube Fragment)
	3033: {13002, 1, 120, 500, 2},  // 黑色小晶块 (Black Cube Fragment)
	3034: {13002, 1, 120, 500, 2},  // 白色小晶块 (White Cube Fragment)
	3035: {13002, 1, 150, 500, 2},  // 红色小晶块 (Red Cube Fragment)
	3036: {13002, 1, 120, 500, 2},  // 蓝色小晶块 (Blue Cube Fragment)
	3262: {13002, 2, 650, 200, 2},  // 金色小晶块 (Gold Cube Fragment)
	3038: {13002, 1, 12000, 20, 1}, // 黑色大晶体
	3039: {13002, 1, 12000, 20, 1}, // 白色大晶体
	3040: {13002, 1, 15000, 20, 1}, // 红色大晶体
	3041: {13002, 1, 12000, 20, 1}, // 蓝色大晶体
	3042: {13002, 1, 8000, 30, 1},  // 无色大晶体

	// Lv.100 Core Tradeable Materials ([free]) -> US100 Category 13002 (Materials)
	10312876: {13002, 1, 6500, 50, 2},  // 堇青石 (Aiolite)
	10312873: {13002, 3, 48000, 10, 2}, // 时间结晶 (Time Crystal)
	3242:     {13002, 2, 95000, 10, 2}, // 矛盾的结晶体 (Crystallized Chaos)
	3243:     {13002, 2, 14000, 20, 1}, // 强烈之痕迹
	3244:     {13002, 2, 180000, 5, 1}, // 浓缩的纯洁之骸
	3332:     {13002, 2, 1800, 50, 1},  // 无尽的永恒
	3341:     {13002, 2, 2400, 50, 1},  // 魔刹石
	10161610: {13002, 2, 1200, 50, 1},  // 诞生之芽
	10099829: {13002, 1, 2800, 30, 1},  // 数据芯片

	// Classic Baseline Materials ([free]) -> US100 Category 13002 (Materials)
	3019: {13002, 1, 320, 50, 1}, // 紫玛瑙
	3020: {13002, 1, 340, 50, 1}, // 黑曜石
	3021: {13002, 1, 360, 50, 1}, // 血滴石
	3022: {13002, 1, 350, 50, 1}, // 海蓝宝石
	3023: {13002, 1, 420, 50, 1}, // 金刚石
	3027: {13002, 1, 480, 40, 1}, // 生锈的铁片
	3028: {13002, 1, 480, 40, 1}, // 破旧的皮革
	3030: {13002, 1, 520, 40, 1}, // 碎布片
	3031: {13002, 1, 560, 40, 1}, // 银锭
	3032: {13002, 1, 620, 30, 1}, // 法罗湾的珍珠
	3043: {13002, 1, 580, 30, 1}, // 黑莲
	3044: {13002, 1, 640, 30, 1}, // 星彩石
	3045: {13002, 1, 660, 30, 1}, // 耀眼星彩石
	3046: {13002, 1, 680, 30, 1},
	3047: {13002, 1, 700, 30, 1},
	3048: {13002, 1, 720, 30, 1},
	3049: {13002, 0, 550, 40, 1},  // 胶水
	3166: {13002, 2, 220, 80, 2},  // 下级元素结晶
	3167: {13002, 3, 950, 30, 1},  // 上级元素结晶
	3300: {13002, 2, 1200, 20, 1}, // 虚空魔石碎片
	3301: {13002, 1, 1800, 20, 1}, // 红色钻石

	// Profession Materials (US100 Category 33004)
	3227:    {33004, 1, 1600, 20, 1}, // 魔力溶解剂
	2610001: {33004, 1, 1400, 15, 1},
	2610002: {33004, 1, 1600, 15, 1},
	2610003: {33004, 1, 1800, 15, 1},
	2610004: {33004, 1, 2000, 15, 1},
	2610005: {33004, 1, 2200, 15, 1},
	2610006: {33004, 1, 2400, 15, 1},
	2610007: {33004, 1, 2600, 15, 1},
	2610008: {33004, 1, 2800, 15, 1},
	2610009: {33004, 1, 3000, 15, 1},
	2610010: {33004, 1, 3200, 15, 1},
	2610015: {33004, 1, 2500, 15, 1},
	2610018: {33004, 1, 2700, 15, 1},
	2610020: {33004, 1, 2900, 15, 1},
	2610024: {33004, 1, 2200, 15, 1}, // 生命之息
	2610027: {33004, 1, 2400, 15, 1}, // 黄金粉末
	2610029: {33004, 1, 2600, 15, 1},
	2610030: {33004, 1, 2800, 15, 1},
	2610031: {33004, 1, 2100, 15, 1}, // 初级蛋白油
	2610042: {33004, 1, 3200, 10, 1}, // 平凡的冒险家灵魂

	// Classic & Profession Consumables / Elixirs / Dolls (US100 Categories 13001/13003/13006 & 33001/33002)
	2600000:  {33001, 1, 2400, 15, 1},
	2600001:  {33001, 1, 2600, 15, 1},
	2600002:  {33001, 1, 3200, 10, 1},
	2600003:  {33001, 1, 3200, 10, 1},
	2600008:  {33001, 2, 4800, 15, 1}, // 诺顿大师HP
	2600009:  {33001, 2, 4800, 15, 1}, // 大师MP
	2600010:  {33001, 2, 5500, 10, 1}, // 和平的呐喊
	2600011:  {33001, 2, 9500, 10, 1}, // 强化命运硬币
	2600018:  {33001, 2, 11000, 5, 1}, // 财宝猎人药水
	2600020:  {33001, 2, 12000, 5, 2}, // 神圣祝福药水
	2600022:  {33001, 2, 9800, 5, 1},  // 霸体护甲药水
	2600023:  {33001, 2, 6800, 10, 1}, // 天堂HP
	2600024:  {33001, 2, 6800, 10, 1}, // 天堂MP
	2600027:  {33001, 2, 14000, 5, 1}, // 神灵庇佑
	2600028:  {33001, 2, 9200, 10, 1}, // 天堂痊愈
	2600030:  {33002, 2, 18000, 3, 1}, // APC人偶
	2600032:  {33002, 2, 22000, 3, 1},
	2600035:  {33002, 2, 25000, 3, 1},
	2600038:  {33002, 2, 28000, 3, 1},
	2600561:  {33001, 2, 8500, 10, 2},  // 顶级力量灵药
	2600562:  {33001, 2, 8500, 10, 2},  // 顶级智力灵药
	2600656:  {33001, 1, 9500, 10, 2},  // 斗神之吼秘药
	10309050: {13006, 4, 120000, 1, 2}, // 灵魂之源礼盒 (1个)
	1005:     {13001, 0, 320, 20, 1},
	1006:     {13001, 0, 480, 20, 1},
	1007:     {13001, 0, 400, 20, 1},
	1008:     {13001, 0, 320, 20, 1},
	1009:     {13001, 0, 350, 20, 1},
	1010:     {13001, 0, 350, 20, 1},
	1016:     {13001, 1, 1400, 15, 1}, // 锐眼药剂
	1017:     {13001, 1, 1200, 15, 1}, // 火蜥蜴药水
	1018:     {13001, 1, 1200, 15, 1}, // 雪杰克药水
	1019:     {13001, 1, 1800, 15, 1}, // 小世界仪
	1107:     {13001, 1, 450, 20, 1},  // 入门HP药剂
	1111:     {13001, 1, 2800, 15, 1}, // 达人HP药剂
	1113:     {13001, 1, 450, 20, 1},  // 入门MP药剂
	1117:     {13001, 1, 2800, 15, 1}, // 达人MP药剂
	6001:     {13003, 0, 520, 20, 1},  // 飞盘
	6002:     {13003, 0, 220, 30, 1},  // 回旋镖
	6003:     {13003, 0, 80, 50, 1},   // 石头
	6004:     {13003, 0, 180, 30, 1},  // 天空树果实
	6005:     {13003, 0, 480, 20, 1},  // 燃烧瓶
	6006:     {13003, 0, 190, 30, 1},  // 砂砾

	// Enchant Cards (36100) & Beads (36200) -> US100 Category 36000
	3600:    {36100, 3, 180000, 1, 1}, // 光之城主赛格哈特 卡片
	3601:    {36100, 3, 220000, 1, 1}, // 长脚罗特斯 卡片
	3602:    {36100, 2, 110000, 1, 1}, // 冰龙斯皮兹 卡片
	3603:    {36100, 2, 95000, 1, 1},
	3604:    {36100, 2, 125000, 1, 1},
	3605:    {36100, 2, 140000, 1, 1},
	3606:    {36100, 2, 160000, 1, 1},
	3607:    {36100, 2, 150000, 1, 1},
	3608:    {36100, 2, 170000, 1, 1},
	3609:    {36100, 2, 190000, 1, 1},
	3619:    {36100, 0, 25000, 1, 1}, // 青哥布林 卡片
	3637:    {36100, 2, 130000, 1, 1},
	3664:    {36100, 2, 165000, 1, 1},
	3665:    {36100, 2, 175000, 1, 1},
	3668:    {36100, 2, 210000, 1, 1},
	3670:    {36100, 2, 230000, 1, 1},
	3672:    {36100, 2, 240000, 1, 1},
	3682:    {36100, 3, 450000, 1, 1}, // 魔剑阿波菲斯 卡片
	2600294: {36200, 2, 180000, 1, 1}, // 附魔宝珠
	2600295: {36200, 2, 190000, 1, 1},
	2600296: {36200, 2, 200000, 1, 1},
	2600297: {36200, 2, 220000, 1, 1},
	2600300: {36200, 3, 320000, 1, 1},
	2600351: {36200, 2, 210000, 1, 1},
	2600355: {36200, 2, 240000, 1, 1},
	2600360: {36200, 3, 350000, 1, 1},

	// Avatar Emblems -> US100 Category 30000 (30001 Red, 30002 Yellow, 30003 Green, 30004 Blue)
	2500005: {30001, 1, 35000, 1, 1},
	2500006: {30001, 1, 35000, 1, 1},
	2500018: {30001, 2, 160000, 1, 1}, // 华丽的红色徽章 [力量]
	2500020: {30001, 2, 160000, 1, 1},
	2500022: {30001, 2, 140000, 1, 1},
	2500031: {30001, 3, 850000, 1, 1}, // 灿烂的红色徽章 [力量]
	2500034: {30001, 3, 850000, 1, 1}, // 灿烂的红色徽章 [智力]
	2510000: {30002, 1, 32000, 1, 1},
	2510002: {30002, 1, 32000, 1, 1},
	2510004: {30002, 2, 120000, 1, 1},
	2510044: {30002, 3, 620000, 1, 1}, // 灿烂的黄色徽章 [攻击速度]
	2520000: {30003, 1, 32000, 1, 1},
	2520002: {30003, 1, 32000, 1, 1},
	2520005: {30003, 2, 130000, 1, 1},
	2520035: {30003, 3, 540000, 1, 1}, // 灿烂的绿色徽章 [物理暴击]
	2530000: {30004, 1, 32000, 1, 1},
	2530003: {30004, 2, 110000, 1, 1},
	2530006: {30004, 2, 130000, 1, 1},
	2540000: {30000, 3, 450000, 1, 1}, // 白金徽章
	2540003: {30000, 3, 480000, 1, 1},
	2540006: {30000, 3, 520000, 1, 1},
}

type curatedEquipmentSpec struct {
	Category     uint16
	Rarity       byte
	BasePrice    uint32
	MinBotOffers int
}

// PVF-verified [sealing] Titles for US100 Category 12500.
var curatedAuctionEquipment = map[uint32]curatedEquipmentSpec{
	500330549: {12500, 2, 450000, 1}, // 明彻之悟
	500330548: {12500, 2, 520000, 1}, // 先驱者的觉悟 - 凯丽
	500330547: {12500, 2, 480000, 1}, // 先驱者的觉悟 - 风振
	500330546: {12500, 2, 500000, 1}, // 先驱者的觉悟 - 西岚
	500330545: {12500, 2, 420000, 1}, // 先驱者的觉悟 - 土罐
	501330000: {12500, 2, 680000, 1}, // 暖色蝴蝶造访
	501330001: {12500, 2, 690000, 1},
	501330003: {12500, 2, 710000, 1},
	501330006: {12500, 2, 740000, 1},
	501330009: {12500, 2, 720000, 1}, // 闪耀蝴蝶访问
	501330012: {12500, 2, 730000, 1},
	501330015: {12500, 2, 760000, 1},
	501330018: {12500, 2, 700000, 1}, // 暗色蝴蝶的造访
	501330021: {12500, 2, 720000, 1},
	501330024: {12500, 2, 750000, 1},
	501330027: {12500, 2, 690000, 1}, // 可爱蝴蝶的造访
	26002:     {12500, 2, 320000, 1}, // 温暖的心
	26003:     {12500, 2, 340000, 1}, // 皇女的护卫
	26007:     {12500, 2, 380000, 1}, // 卫冕冠军
	26008:     {12500, 2, 360000, 1}, // 阿拉德的注视者
	26014:     {12500, 2, 410000, 1}, // 领悟者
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
		return 13002, true
	case "[material expert job]", "[unlimited town and dungeon]":
		return 33004, true
	case "[avatar emblem]":
		return 30000, true
	case "[monster tarot card]":
		return 36100, true
	case "[enchant waste]":
		return 36200, true
	case "[recipe]":
		return 31000, true
	case "[creature]", "[creature egg]":
		return 14000, true
	case "[quest]", "[quest receive]":
		return 0, false
	default:
		if stackType == "" {
			return 0, false
		}
		return 13001, true
	}
}

var weaponSubfolderCategories = map[string]uint16{
	// Slayer / Dark Knight (10101)
	"ssword": 10102, "katana": 10103, "club": 10104, "hsword": 10105, "beamsword": 10106,
	// Fighter (10201)
	"knuckle": 10202, "gauntlet": 10203, "claw": 10204, "boxglove": 10205, "tonfa": 10206,
	// Gunner (10301)
	"revolver": 10302, "automatic": 10303, "musket": 10304, "hcannon": 10305, "bowgun": 10306,
	// Mage / Creator (10401)
	"spear": 10402, "pole": 10403, "rod": 10404, "staff": 10405, "broom": 10406,
	// Priest (10501)
	"cross": 10502, "rosary": 10503, "totem": 10504, "scythe": 10505, "axe": 10506,
	// Thief (10601)
	"dagger": 10602, "twinsword": 10603, "wand": 10605, "chakraweapon": 10606,
	// Demonic Lancer (10801)
	"pike": 10802, "halberd": 10803, "beamspear": 10804, "javelin": 10805,
	// Agent (10901)
	"lblade": 10902, "sblade": 10903, "mswd": 10904, "coreswd": 10905,
}

func armorMaterialOffset(lowerPath string, fields map[string][]pvf.Token) uint16 {
	if fields != nil {
		if st, ok := fieldInt(fields, "[sub type]"); ok && st >= 0 && st <= 4 {
			return uint16(st + 1)
		}
	}
	switch {
	case strings.Contains(lowerPath, "/cloth/"):
		return 1
	case strings.Contains(lowerPath, "/leather/"):
		return 2
	case strings.Contains(lowerPath, "/larmor/"):
		return 3
	case strings.Contains(lowerPath, "/harmor/"):
		return 4
	case strings.Contains(lowerPath, "/plate/"):
		return 5
	default:
		return 0
	}
}

func equipmentCategoryForRow(equipType, lowerPath string, fields map[string][]pvf.Token) (uint16, bool) {
	switch equipType {
	case "[weapon]":
		sub := auctionEquipmentSubSlot(equipType, lowerPath)
		if cat, ok := weaponSubfolderCategories[sub]; ok {
			return cat, true
		}
		return 10000, true
	case "[coat]":
		return 11100 + armorMaterialOffset(lowerPath, fields), true
	case "[shoulder]":
		return 11200 + armorMaterialOffset(lowerPath, fields), true
	case "[pants]":
		return 11300 + armorMaterialOffset(lowerPath, fields), true
	case "[shoes]":
		return 11400 + armorMaterialOffset(lowerPath, fields), true
	case "[waist]":
		return 11500 + armorMaterialOffset(lowerPath, fields), true
	case "[amulet]":
		return 12001, true
	case "[ring]":
		return 12002, true
	case "[wrist]":
		return 12003, true
	case "[support]":
		return 32001, true
	case "[magic stone]":
		return 32100, true
	case "[earring]":
		return 32200, true
	case "[title name]":
		return 12500, true
	default:
		return 0, false
	}
}

func equipmentCategory(equipType string) (uint16, bool) {
	return equipmentCategoryForRow(equipType, "", nil)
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
	case code >= 17000 && code < 19000:
		return 17000
	case code >= 30000 && code < 31000:
		return 30000
	case code >= 31000 && code < 32000:
		return 31000
	case code >= 32000 && code < 33000:
		return 32000
	case code >= 33000 && code < 34000:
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
	if offerCat == queryCat {
		return true
	}
	if auctionCategoryTop(offerCat) != topQuery {
		return false
	}
	if queryCat == topQuery {
		return true
	}
	switch queryCat {
	// Weapon class parents (10101..10901) match leaf weapon types [parent..parent+5]
	case 10101, 10201, 10301, 10401, 10501, 10601, 10801, 10901:
		return offerCat >= queryCat && offerCat <= queryCat+5
	// Weapon Avatar class parents (35101..35901) match [parent..parent+5]
	case 35101, 35201, 35301, 35401, 35501, 35601, 35801, 35901:
		return offerCat >= queryCat && offerCat <= queryCat+5
	// Armor slot parents (11100..11500) match materials [slot..slot+5]
	case 11100, 11200, 11300, 11400, 11500:
		return offerCat >= queryCat && offerCat <= queryCat+5
	// Special equipment mid-level parents
	case 32001:
		return offerCat >= 32001 && offerCat <= 32017
	case 32100:
		return offerCat >= 32100 && offerCat <= 32116
	// Consumable/Material group (13007 -> 13100..13113)
	case 13007:
		return offerCat >= 13100 && offerCat <= 13113
	// Emblem mid-level groups
	case 30030:
		return offerCat >= 30030 && offerCat <= 30046
	case 30100:
		return offerCat >= 30100 && offerCat <= 30103
	// Recipe mid-level groups
	case 31001:
		return offerCat >= 31001 && offerCat <= 31011
	case 31101:
		return offerCat >= 31101 && offerCat <= 31106
	case 31201:
		return offerCat >= 31201 && offerCat <= 31204
	case 31301:
		return offerCat >= 31301 && offerCat <= 31306
	}
	// Avatar class parents (15001..16501, 17001..18501) end in 01.
	if (topQuery == 15000 || topQuery == 17000) && queryCat%100 == 1 {
		return offerCat >= queryCat && offerCat <= queryCat+11
	}
	return false
}

func isExcludedAuctionStackablePath(path string) bool {
	lp := strings.ToLower(strings.ReplaceAll(path, "\\", "/"))
	if strings.Contains(lp, "/pvpcard/") || strings.Contains(lp, "/pvp/") ||
		strings.Contains(lp, "/dummy/") || strings.Contains(lp, "/temp/") ||
		strings.Contains(lp, "/test/") || strings.Contains(lp, "/jumping/") {
		return true
	}
	base := lp
	if slash := strings.LastIndexByte(lp, '/'); slash >= 0 {
		base = lp[slash+1:]
	}
	return strings.HasPrefix(base, "test_") || strings.Contains(base, "_test.") || strings.Contains(base, "dummy")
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
			if !isCurated && (it.Nameless || isExcludedAuctionStackablePath(it.Script.Path)) {
				// Skip client-nameless stackables (unlocalized/placeholder cards & mats) and PvP/dummy/test items unless curated.
				continue
			}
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
			if row.Nameless {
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
			cat, ok := equipmentCategoryForRow(eqType, lowerPath, row.Fields)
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
			if auctionCategoryTop(cat) == 12500 { // Title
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
		topCat := auctionCategoryTop(meta.Category)
		if meta.ItemKind == "equipment" && meta.MinLevel < 10 && topCat != 12500 {
			continue
		}
		idx.lists[topCat] = append(idx.lists[topCat], meta)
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
		if cat == 10000 || cat == 11000 || cat == 12000 || cat == 32000 {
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
	catBuckets := make(map[uint16]map[int][]auctionItemMeta)
	var cats []uint16
	for _, r := range rows {
		tierMap, ok := catBuckets[r.Category]
		if !ok {
			tierMap = make(map[int][]auctionItemMeta)
			catBuckets[r.Category] = tierMap
			cats = append(cats, r.Category)
		}
		tier := auctionLevelTier(r.MinLevel)
		tierMap[tier] = append(tierMap[tier], r)
	}
	sort.Slice(cats, func(i, j int) bool { return cats[i] < cats[j] })
	orderedByCat := make(map[uint16][]auctionItemMeta, len(cats))
	for _, c := range cats {
		tierMap := catBuckets[c]
		var tiers []int
		totalInCat := 0
		for t, list := range tierMap {
			tiers = append(tiers, t)
			totalInCat += len(list)
		}
		sort.Ints(tiers)
		merged := make([]auctionItemMeta, 0, totalInCat)
		for len(merged) < totalInCat {
			progressed := false
			for _, t := range tiers {
				b := tierMap[t]
				if len(b) == 0 {
					continue
				}
				merged = append(merged, b[0])
				tierMap[t] = b[1:]
				progressed = true
			}
			if !progressed {
				break
			}
		}
		orderedByCat[c] = merged
	}
	out := make([]auctionItemMeta, 0, len(rows))
	for len(out) < len(rows) {
		progressed := false
		for _, c := range cats {
			b := orderedByCat[c]
			if len(b) == 0 {
				continue
			}
			out = append(out, b[0])
			orderedByCat[c] = b[1:]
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
	mu                   sync.Mutex
	store                *storage.Store
	catalog              *auctionCatalogIndex
	rules                storage.TownAuctionRules
	policyPath           string
	sellerNames          []string
	seeded               bool
	categoriesBackfilled bool
	upgradesBackfilled   bool
	rng                  *rand.Rand
	lastTickAt           time.Time
	tickSeq              int64
	catTrends            map[uint16]int
	tmplTrends           map[uint32]int
	asyncPulsing         atomic.Bool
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
		rng:         rand.New(rand.NewSource(time.Now().UnixNano())),
		catTrends:   make(map[uint16]int),
		tmplTrends:  make(map[uint32]int),
	}
}

func (m *townAuctionAIMarket) ensureRuntimeLocked() {
	if m.rng == nil {
		m.rng = rand.New(rand.NewSource(time.Now().UnixNano()))
	}
	if m.catTrends == nil {
		m.catTrends = make(map[uint16]int)
	}
	if m.tmplTrends == nil {
		m.tmplTrends = make(map[uint32]int)
	}
}

func (m *townAuctionAIMarket) advanceMarketTrendsLocked() {
	m.ensureRuntimeLocked()
	m.tickSeq++
	for _, qp := range aiCategoryQuotaPlan() {
		delta := m.rng.Intn(5) - 2 // smooth random walk in -2%..+2%
		cur := clampInt(m.catTrends[qp.Category]+delta, -12, 12)
		m.catTrends[qp.Category] = cur
	}
	// Slowly drift any previously tracked per-template demand wave.
	for tmpl, cur := range m.tmplTrends {
		next := clampInt(cur+m.rng.Intn(5)-2, -10, 10)
		m.tmplTrends[tmpl] = next
	}
}

func (m *townAuctionAIMarket) templateTrendLocked(tmpl uint32) int {
	if m.tmplTrends == nil {
		return 0
	}
	t, ok := m.tmplTrends[tmpl]
	if !ok && m.rng != nil {
		t = m.rng.Intn(9) - 4
		m.tmplTrends[tmpl] = t
	}
	return t
}

// TriggerAsyncPulse refreshes a stale AI market asynchronously without stalling
// player auction searches on background writes, except on the initial empty tick.
func (m *townAuctionAIMarket) TriggerAsyncPulse(ctx context.Context, now time.Time, maxAge time.Duration) {
	if m == nil {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	m.mu.Lock()
	isFirst := m.lastTickAt.IsZero()
	stale := isFirst || now.Sub(m.lastTickAt) >= maxAge
	m.mu.Unlock()
	if !stale {
		return
	}
	if isFirst {
		_, _ = m.Tick(ctx, now)
		return
	}
	if !m.asyncPulsing.CompareAndSwap(false, true) {
		return
	}
	go func(tickNow time.Time) {
		defer m.asyncPulsing.Store(false)
		bgCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_, _ = m.Tick(bgCtx, tickNow)
	}(now)
}

// PulseIfStale advances the AI market immediately when maxAge has elapsed since the
// previous tick, keeping search results live while preserving short-window pagination.
func (m *townAuctionAIMarket) PulseIfStale(ctx context.Context, now time.Time, maxAge time.Duration) (int, error) {
	if m == nil {
		return 0, nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	m.mu.Lock()
	stale := m.lastTickAt.IsZero() || now.Sub(m.lastTickAt) >= maxAge
	m.mu.Unlock()
	if !stale {
		return 0, nil
	}
	return m.Tick(ctx, now)
}

func (m *townAuctionAIMarket) SetPolicyPath(path string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.policyPath = path
	m.mu.Unlock()
}

func (m *townAuctionAIMarket) currentPolicy() events.AIPolicy {
	if m == nil || m.policyPath == "" {
		return events.DefaultAIPolicy()
	}
	return events.LoadAIPolicyBestEffort(m.policyPath)
}

func (m *townAuctionAIMarket) ensureSellerNames(needed int) {
	if m == nil || needed <= len(m.sellerNames) {
		return
	}
	more := generateRandomAINames(time.Now().UnixNano()+int64(needed), needed)
	seen := make(map[string]bool, len(m.sellerNames)+len(more))
	for _, s := range m.sellerNames {
		seen[s] = true
	}
	for _, s := range more {
		if len(m.sellerNames) >= needed {
			break
		}
		if !seen[s] {
			seen[s] = true
			m.sellerNames = append(m.sellerNames, s)
		}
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
		{13000, 105}, // Consumables & Materials (13001/13002/13003/13006)
		{36000, 65},  // Enchant Cards & Beads (36100/36200)
		{33000, 55},  // Profession Consumables, Dolls & Materials (33001/33002/33004)
		{30000, 55},  // Avatar Emblems (30001..30004)
		{12500, 35},  // Titles
		{10000, 70},  // Weapons
		{11000, 65},  // Armor
		{12000, 35},  // Accessories
		{32000, 35},  // Special Equipment (Sub Equip, Magic Stone, Earrings)
	}
}

func scaledCategoryQuotaPlan(targetTotal int) []struct {
	Category uint16
	Target   int
} {
	base := aiCategoryQuotaPlan()
	if targetTotal <= 0 {
		for i := range base {
			base[i].Target = 0
		}
		return base
	}
	baseSum := 0
	for _, qp := range base {
		baseSum += qp.Target
	}
	if targetTotal == baseSum || baseSum <= 0 {
		return base
	}
	allocated := 0
	for i := range base {
		scaled := (base[i].Target * targetTotal) / baseSum
		base[i].Target = scaled
		allocated += scaled
	}
	for i := 0; allocated < targetTotal; i = (i + 1) % len(base) {
		base[i].Target++
		allocated++
	}
	return base
}

func botSellerLimitForTarget(targetListings int) int {
	if targetListings > storage.TownAuctionMarketLimit {
		return storage.TownAuctionSellerMaxLimit
	}
	return storage.TownAuctionSellerLimit
}

func (m *townAuctionAIMarket) planCategoryQuotas(targetTotal, maxPerTmpl int) []struct {
	Category uint16
	Target   int
} {
	if targetTotal <= 520 {
		return scaledCategoryQuotaPlan(targetTotal)
	}
	if maxPerTmpl < 1 {
		maxPerTmpl = 1
	}
	plan := aiCategoryQuotaPlan()
	baseSum := 0
	var populated []int
	totalCap := 0
	for i, qp := range plan {
		poolLen := len(m.catalog.lists[qp.Category])
		if poolLen == 0 {
			plan[i].Target = 0
			continue
		}
		populated = append(populated, i)
		capForCat := poolLen * maxPerTmpl
		if capForCat < qp.Target {
			capForCat = qp.Target
		}
		totalCap += poolLen
		baseSum += qp.Target
	}
	if len(populated) == 0 {
		return plan
	}
	if targetTotal <= baseSum {
		return scaledCategoryQuotaPlan(targetTotal)
	}
	extra := targetTotal - baseSum
	if totalCap > 0 {
		distributed := 0
		for _, idx := range populated {
			poolLen := len(m.catalog.lists[plan[idx].Category])
			share := (extra * poolLen) / totalCap
			maxExtra := poolLen*maxPerTmpl - plan[idx].Target
			if maxExtra < 0 {
				maxExtra = 0
			}
			if share > maxExtra {
				share = maxExtra
			}
			plan[idx].Target += share
			distributed += share
		}
		extra -= distributed
	}
	for k := 0; extra > 0; k++ {
		idx := populated[k%len(populated)]
		plan[idx].Target++
		extra--
	}
	return plan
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

func isUpgradableAuctionCategory(cat uint16) bool {
	switch auctionCategoryTop(cat) {
	case 10000, 11000, 12000, 32000:
		return true
	default:
		return false
	}
}

func rollBotEquipmentUpgrade(rng *rand.Rand, category uint16, template uint32, durability uint16, allowZero bool) (upgrade byte, eqRaw json.RawMessage, priceMultPct int) {
	if rng == nil || !isUpgradableAuctionCategory(category) {
		return 0, nil, 100
	}
	var pct int
	if allowZero {
		roll := rng.Intn(100)
		switch {
		case roll < 35:
			upgrade = 0
			pct = 100
		case roll < 70:
			upgrade = byte(4 + rng.Intn(6)) // +4..+9
			pct = 100 + int(upgrade)*4
		case roll < 92:
			upgrade = byte(10 + rng.Intn(3)) // +10..+12
			pct = 100 + int(upgrade)*7
		default:
			upgrade = byte(13 + rng.Intn(3)) // +13..+15
			pct = 100 + int(upgrade)*12
		}
	} else {
		roll := rng.Intn(65)
		switch {
		case roll < 35:
			upgrade = byte(4 + rng.Intn(6))
			pct = 100 + int(upgrade)*4
		case roll < 57:
			upgrade = byte(10 + rng.Intn(3))
			pct = 100 + int(upgrade)*7
		default:
			upgrade = byte(13 + rng.Intn(3))
			pct = 100 + int(upgrade)*12
		}
	}

	var sepUpg byte
	if auctionCategoryTop(category) == 10000 && rng.Intn(4) == 0 {
		sepUpg = byte(3 + rng.Intn(6)) // +3..+8 refine on weapons
	}
	var ampType byte
	var ampVal uint16
	if upgrade >= 7 && rng.Intn(100) < 18 {
		ampType = byte(1 + rng.Intn(4))
		ampVal = uint16(12 + int(upgrade)*8)
	}
	if sepUpg > 0 || ampType > 0 {
		dur := durability
		if dur == 0 {
			dur = 35
		}
		if raw, err := json.Marshal(inventory.BagEquipment{
			Template:        template,
			Durability:      dur,
			Upgrade:         upgrade,
			SeparateUpgrade: sepUpg,
			AmplifyType:     ampType,
			AmplifyValue:    ampVal,
		}); err == nil {
			eqRaw = raw
		}
	}
	return upgrade, eqRaw, pct
}

func scaleOfferPrice(base uint32, pct int) uint32 {
	if base < 10 {
		base = 10
	}
	pct = clampInt(pct, 68, 280)
	p := int64(base) * int64(pct) / 100
	if p < 10 {
		p = 10
	}
	if p > math.MaxInt32/200 {
		p = int64(base)
	}
	if p >= 500 {
		p = (p / 10) * 10
	}
	return uint32(p)
}

func buildDynamicBotAuctionOffer(rng *rand.Rand, sellerID int64, botName string, chosen auctionItemMeta, variant int, catTrend, tmplTrend int, nowSec, tickSeq int64) storage.TownAuctionOffer {
	if rng == nil {
		return buildBotAuctionOffer(sellerID, botName, chosen, variant, nowSec, tickSeq+nowSec)
	}
	upgrade, eqRaw, upgPct := rollBotEquipmentUpgrade(rng, chosen.Category, chosen.Template, chosen.Durability, true)
	pct := upgPct + catTrend + tmplTrend + (rng.Intn(20) - 9) // -9% .. +10% individual listing variance
	if rng.Intn(10) == 0 {
		pct -= 10 + rng.Intn(9) // occasional flash bargain undercut
	}
	unitPrice := scaleOfferPrice(chosen.BasePrice, pct)

	stackCount := chosen.DefaultStack
	if chosen.ItemKind == "equipment" || stackCount == 0 {
		stackCount = 1
	} else {
		switch rng.Intn(5) {
		case 1:
			if stackCount >= 10 {
				stackCount = stackCount / 2
			}
		case 2:
			if stackCount >= 100 {
				stackCount = stackCount / 5
			}
		case 3:
			if stackCount >= 20 {
				stackCount = stackCount / 4
			}
		case 4:
			if stackCount <= 250 {
				stackCount = stackCount * uint32(2+rng.Intn(3))
			}
		}
		if stackCount == 0 {
			stackCount = 1
		}
	}
	for uint64(unitPrice)*uint64(stackCount) > math.MaxInt32/2 && stackCount > 1 {
		stackCount = stackCount / 2
	}
	stagger := int64(4+rng.Intn(20)) * 3600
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
		Equipment:     eqRaw,
		Rarity:        chosen.Rarity,
		MinLevel:      chosen.MinLevel,
		CreatedAt:     nowSec,
		ExpiresAt:     nowSec + stagger,
	}
}

func buildBotAuctionOffer(sellerID int64, botName string, chosen auctionItemMeta, variant int, nowSec, hourBucket int64) storage.TownAuctionOffer {
	var upgrade byte
	priceBase := chosen.BasePrice
	if isUpgradableAuctionCategory(chosen.Category) && (variant%4 == 1) {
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
// rotate bot stock in real time, advances market price trends, guarantees
// curated staple supply, and fills category quotas with fresh random items.
func (m *townAuctionAIMarket) Tick(ctx context.Context, now time.Time) (int, error) {
	if m == nil || m.store == nil || m.catalog == nil {
		return 0, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	if now.IsZero() {
		now = time.Now()
	}
	nowSec := now.Unix()
	if nowSec <= 0 {
		nowSec = time.Now().Unix()
	}
	m.advanceMarketTrendsLocked()

	m.ensureSeededHistory(ctx, nowSec)
	pol := m.currentPolicy().Auction
	targetListings := pol.TargetListings
	if !pol.Enabled {
		targetListings = 0
	}
	buyMaxPct := pol.BuyMaxPricePct
	if buyMaxPct < 80 {
		buyMaxPct = 80
	}
	maxPerTmpl := pol.MaxPerTemplate
	if maxPerTmpl < 1 {
		maxPerTmpl = 1
	}

	botSellerLimit := botSellerLimitForTarget(targetListings)
	effectiveSellerCount := auctionBotSellerCount
	if needSellers := (targetListings+botSellerLimit-1)/botSellerLimit + 16; needSellers > effectiveSellerCount {
		effectiveSellerCount = needSellers
	}
	m.ensureSellerNames(effectiveSellerCount)
	effectiveMarketLimit := storage.TownAuctionMarketLimit
	if targetListings+storage.TownAuctionMarketLimit > effectiveMarketLimit {
		effectiveMarketLimit = targetListings + storage.TownAuctionMarketLimit
	}

	// 1. Expire old player and AI offers strictly per auction rules (24h).
	_, _, _ = m.store.ExpireTownAuctionOffers(ctx, nowSec)

	// 2. Inspect active offers, collect untradeable legacy bot offers, evaluate player offers.
	rawActive, err := m.store.ListAllActiveAuctionOffers(ctx, nowSec)
	if err != nil {
		return 0, err
	}

	botSellerCounts := make(map[int64]int, effectiveSellerCount)
	botTemplates := make(map[uint32]int)
	catCounts := make(map[uint16]int)
	leafCatCounts := make(map[uint16]int)
	botOffers := make([]storage.TownAuctionOffer, 0, len(rawActive))
	var toDelete []uint64
	activeBotCount := 0
	playerBuys := 0
	totalOffers := 0

	for _, o := range rawActive {
		if o.IsBot {
			if !m.catalog.IsTradeable(o.Template) {
				toDelete = append(toDelete, o.ID)
				continue
			}
			botSellerCounts[o.Seller]++
			botTemplates[o.Template]++
			catCounts[auctionCategoryTop(o.Category)]++
			leafCatCounts[o.Category]++
			botOffers = append(botOffers, o)
			activeBotCount++
			totalOffers++
			continue
		}
		totalOffers++
		if !pol.BuyPlayerOffers || playerBuys >= 6 {
			continue
		}
		// AI buyer evaluates player offers at least 30s old (or 15s for deep bargains <= 85%)
		// priced up to <= buyMaxPct% baseline. Overpriced offers remain until expiry.
		age := int64(auctionAIBuyMinAgeSec)
		if o.CreatedAt > 0 {
			age = nowSec - o.CreatedAt
		}
		ref := m.baselineUnitPrice(ctx, o.Template)
		isDeepBargain := uint64(o.UnitPrice)*100 <= uint64(ref)*85
		if age < auctionAIBuyMinAgeSec && !(isDeepBargain && age >= 15) {
			continue
		}
		maxAcceptable := uint64(ref) * uint64(buyMaxPct) / 100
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

	// 2a. One-time backfill on existing DBs whose bot offers carry legacy category codes.
	if !m.categoriesBackfilled && len(botOffers) > 0 {
		var catBackfill []storage.TownAuctionOffer
		for i := range botOffers {
			o := botOffers[i]
			meta, ok := m.catalog.Lookup(o.Template)
			if !ok || meta.Category == 0 || o.Category == meta.Category {
				continue
			}
			oldTop := auctionCategoryTop(o.Category)
			newTop := auctionCategoryTop(meta.Category)
			if oldTop != newTop {
				if catCounts[oldTop] > 0 {
					catCounts[oldTop]--
				}
				catCounts[newTop]++
			}
			if leafCatCounts[o.Category] > 0 {
				leafCatCounts[o.Category]--
			}
			leafCatCounts[meta.Category]++
			botOffers[i].Category = meta.Category
			catBackfill = append(catBackfill, botOffers[i])
		}
		if len(catBackfill) > 0 {
			_, _ = m.store.UpdateBotAuctionOffers(ctx, catBackfill)
		}
		m.categoriesBackfilled = true
	}

	// 2b. One-time backfill on existing DBs where too many bot equipment offers have +0 upgrade.
	if !m.upgradesBackfilled && targetListings > 0 && len(botOffers) > 0 {
		eqTotal, eqUpgraded := 0, 0
		for _, o := range botOffers {
			if o.ItemKind == "equipment" && isUpgradableAuctionCategory(o.Category) {
				eqTotal++
				if o.Upgrade > 0 {
					eqUpgraded++
				}
			}
		}
		if eqTotal > 0 && eqUpgraded*100/eqTotal < 45 {
			var backfill []storage.TownAuctionOffer
			for i := range botOffers {
				o := botOffers[i]
				if o.ItemKind != "equipment" || o.Upgrade > 0 || !isUpgradableAuctionCategory(o.Category) {
					continue
				}
				if m.rng.Intn(100) >= 65 {
					continue
				}
				upg, eqRaw, multPct := rollBotEquipmentUpgrade(m.rng, o.Category, o.Template, o.Durability, false)
				if upg == 0 {
					continue
				}
				basePrice := o.UnitPrice
				if meta, ok := m.catalog.Lookup(o.Template); ok && meta.BasePrice > 0 {
					basePrice = meta.BasePrice
				}
				newPrice := scaleOfferPrice(basePrice, multPct+(m.rng.Intn(16)-7))
				botOffers[i].Upgrade = upg
				botOffers[i].Equipment = eqRaw
				botOffers[i].UnitPrice = newPrice
				backfill = append(backfill, botOffers[i])
			}
			if len(backfill) > 0 {
				_, _ = m.store.UpdateBotAuctionOffers(ctx, backfill)
			}
		}
		m.upgradesBackfilled = true
	}

	// 3. Organic bot-to-bot turnover: buy 4-10 mature/bargain bot offers each tick
	// so reference price graphs and listed stock update continuously.
	if pol.BotTurnoverEnabled && targetListings > 0 && len(botOffers) > 0 {
		type turnoverCand struct {
			idx   int
			offer storage.TownAuctionOffer
			score int64
		}
		candidates := make([]turnoverCand, 0, len(botOffers))
		for i, o := range botOffers {
			if o.CreatedAt > 0 && nowSec-o.CreatedAt < 15 {
				continue
			}
			// Favor bargains & older offers, plus random interest jitter.
			score := (nowSec - o.CreatedAt) + int64(m.rng.Intn(90))
			if meta, ok := m.catalog.Lookup(o.Template); ok && meta.BasePrice > 0 && o.UnitPrice < meta.BasePrice {
				score += 120
			}
			candidates = append(candidates, turnoverCand{idx: i, offer: o, score: score})
		}
		sort.Slice(candidates, func(i, j int) bool {
			if candidates[i].score != candidates[j].score {
				return candidates[i].score > candidates[j].score
			}
			return candidates[i].offer.ID < candidates[j].offer.ID
		})
		maxTrades := 4 + m.rng.Intn(7)
		if maxTrades > len(candidates) {
			maxTrades = len(candidates)
		}
		trades := make([]storage.BotAuctionTrade, 0, maxTrades)
		tradeCandIdx := make([]int, 0, maxTrades)
		for _, cand := range candidates[:maxTrades] {
			o := cand.offer
			buyerIdx := m.rng.Intn(effectiveSellerCount)
			buyerBotID := auctionBotSellerBaseID - int64(buyerIdx)
			if buyerBotID == o.Seller {
				buyerIdx = (buyerIdx + 1) % effectiveSellerCount
				buyerBotID = auctionBotSellerBaseID - int64(buyerIdx)
			}
			qty := o.Count
			if o.ItemKind != "equipment" && o.Count >= 20 {
				qty = o.Count / 2
			}
			trades = append(trades, storage.BotAuctionTrade{
				OfferID:    o.ID,
				BuyerBotID: buyerBotID,
				Qty:        qty,
			})
			tradeCandIdx = append(tradeCandIdx, cand.idx)
		}
		if results, berr := m.store.BotBuyBotAuctionOffersBatch(ctx, trades, nowSec); berr == nil {
			for i, res := range results {
				if !res.Bought {
					continue
				}
				cIdx := tradeCandIdx[i]
				o := botOffers[cIdx]
				if res.Remaining == 0 {
					botOffers[cIdx].ID = 0
					botSellerCounts[o.Seller]--
					botTemplates[o.Template]--
					catCounts[auctionCategoryTop(o.Category)]--
					leafCatCounts[o.Category]--
					activeBotCount--
					totalOffers--
				} else {
					botOffers[cIdx].Count = res.Remaining
				}
			}
		}
	}

	var toAdd []storage.TownAuctionOffer
	botCursor := m.rng.Intn(effectiveSellerCount)
	pickBot := func() (int64, string, bool) {
		for tried := 0; tried < effectiveSellerCount; tried++ {
			idx := (botCursor + tried) % effectiveSellerCount
			sellerID := auctionBotSellerBaseID - int64(idx)
			if botSellerCounts[sellerID] < botSellerLimit {
				botSellerCounts[sellerID]++
				botCursor = (idx + 1) % effectiveSellerCount
				return sellerID, m.sellerName(idx), true
			}
		}
		return 0, "", false
	}

	deleteBotOfferIdx := func(idx int) bool {
		if idx < 0 || idx >= len(botOffers) || botOffers[idx].ID == 0 {
			return false
		}
		target := botOffers[idx]
		toDelete = append(toDelete, target.ID)
		botOffers[idx].ID = 0
		botSellerCounts[target.Seller]--
		botTemplates[target.Template]--
		catCounts[auctionCategoryTop(target.Category)]--
		leafCatCounts[target.Category]--
		activeBotCount--
		totalOffers--
		return true
	}

	// 3b. Active stock rotation: delist 3-7 stale/non-staple bot offers per tick so
	// fresh random equipment/cards/materials rotate in at new trend prices even at cap.
	if pol.BotTurnoverEnabled && targetListings > 0 && activeBotCount > 0 {
		rotateQuota := 3 + m.rng.Intn(5)
		type rotateCand struct {
			idx   int
			score int
		}
		rotCands := make([]rotateCand, 0, len(botOffers))
		for i, o := range botOffers {
			if o.ID == 0 || (o.CreatedAt > 0 && nowSec-o.CreatedAt < 10) {
				continue
			}
			minKeep := curatedMinBotOffers(o.Template)
			if minKeep > 0 && botTemplates[o.Template] <= minKeep {
				continue
			}
			score := botTemplates[o.Template]*15 + m.rng.Intn(40)
			if minKeep == 0 {
				score += 50
			}
			rotCands = append(rotCands, rotateCand{idx: i, score: score})
		}
		sort.Slice(rotCands, func(i, j int) bool {
			return rotCands[i].score > rotCands[j].score
		})
		rotated := 0
		for _, rc := range rotCands {
			if rotated >= rotateQuota {
				break
			}
			if minKeep := curatedMinBotOffers(botOffers[rc.idx].Template); minKeep > 0 && botTemplates[botOffers[rc.idx].Template] <= minKeep {
				continue
			}
			if deleteBotOfferIdx(rc.idx) {
				rotated++
			}
		}
	}

	pruneExcessBotOffer := func(forceAny bool) bool {
		// Prefer pruning excess non-curated offers or over-duplicated templates (> 2).
		bestIdx := -1
		bestScore := -1
		for i, o := range botOffers {
			if o.ID == 0 {
				continue
			}
			minKeep := curatedMinBotOffers(o.Template)
			cnt := botTemplates[o.Template]
			if !forceAny && minKeep > 0 && cnt <= minKeep {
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
		if bestIdx < 0 && forceAny {
			for i := len(botOffers) - 1; i >= 0; i-- {
				if botOffers[i].ID != 0 {
					bestIdx = i
					break
				}
			}
		}
		if bestIdx < 0 {
			return false
		}
		return deleteBotOfferIdx(bestIdx)
	}

	// Trim down immediately when targetListings was lowered or Auction AI was disabled.
	if targetListings == 0 {
		for i := range botOffers {
			deleteBotOfferIdx(i)
		}
	} else {
		for activeBotCount > targetListings {
			if !pruneExcessBotOffer(false) && !pruneExcessBotOffer(true) {
				break
			}
		}
	}
	if targetListings == 0 {
		if len(toDelete) > 0 {
			_, _ = m.store.DeleteTownAuctionBotOffers(ctx, toDelete)
		}
		m.lastTickAt = now
		return 0, nil
	}

	// 4. Guarantee curated staple items (all 6 cubes, Lv.100 mats, potions, cards, emblems, titles)
	// are stocked even on pre-existing saturated DBs, up to targetListings.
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
			if activeBotCount+len(toAdd) >= targetListings {
				break
			}
			if totalOffers+len(toAdd) >= effectiveMarketLimit-64 {
				if !pruneExcessBotOffer(false) {
					break
				}
			}
			sellerID, botName, picked := pickBot()
			if !picked {
				if !pruneExcessBotOffer(false) {
					break
				}
				sellerID, botName, picked = pickBot()
				if !picked {
					break
				}
			}
			variant := botTemplates[id] + int(id%7)
			toAdd = append(toAdd, buildDynamicBotAuctionOffer(
				m.rng, sellerID, botName, meta, variant,
				m.catTrends[meta.Category], m.templateTrendLocked(meta.Template), nowSec, m.tickSeq,
			))
			botTemplates[meta.Template]++
			catCounts[auctionCategoryTop(meta.Category)]++
			leafCatCounts[meta.Category]++
		}
	}

	// 5. Fill remaining category quotas up to targetListings and effectiveMarketLimit.
	pickForCategory := func(cat uint16) (auctionItemMeta, bool) {
		pool := m.catalog.lists[cat]
		if len(pool) == 0 {
			return auctionItemMeta{}, false
		}
		if cat == 10000 || cat == 11000 || cat == 12000 || cat == 32000 {
			minLeafCount := math.MaxInt
			var targetLeaf uint16
			for _, cand := range pool {
				if cnt := leafCatCounts[cand.Category]; cnt < minLeafCount {
					minLeafCount = cnt
					targetLeaf = cand.Category
				}
			}
			if minLeafCount == 0 && targetLeaf != 0 {
				var leafPool []auctionItemMeta
				for _, cand := range pool {
					if cand.Category == targetLeaf {
						leafPool = append(leafPool, cand)
					}
				}
				if len(leafPool) > 0 {
					startOff := m.rng.Intn(len(leafPool))
					chosenLeaf := leafPool[startOff]
					for step := 0; step < len(leafPool); step++ {
						cand := leafPool[(startOff+step)%len(leafPool)]
						if botTemplates[cand.Template] < maxPerTmpl {
							chosenLeaf = cand
							break
						}
					}
					return chosenLeaf, true
				}
			}
		}
		startOffset := m.rng.Intn(len(pool))
		chosen := pool[startOffset]
		foundUnderCap := false
		for step := 0; step < len(pool); step++ {
			cand := pool[(startOffset+step)%len(pool)]
			if botTemplates[cand.Template] < maxPerTmpl {
				chosen = cand
				foundUnderCap = true
				break
			}
		}
		if !foundUnderCap {
			bestCnt := botTemplates[chosen.Template]
			for step := 0; step < len(pool); step++ {
				cand := pool[(startOffset+step)%len(pool)]
				if c := botTemplates[cand.Template]; c < bestCnt {
					bestCnt = c
					chosen = cand
				}
			}
		}
		return chosen, true
	}

	quotas := m.planCategoryQuotas(targetListings, maxPerTmpl)
	for _, qp := range quotas {
		pool := m.catalog.lists[qp.Category]
		if len(pool) == 0 {
			continue
		}
		need := qp.Target - catCounts[qp.Category]
		if need <= 0 {
			continue
		}
		for n := 0; n < need; n++ {
			if activeBotCount+len(toAdd) >= targetListings || totalOffers+len(toAdd) >= effectiveMarketLimit-64 {
				break
			}
			sellerID, botName, ok := pickBot()
			if !ok {
				break
			}
			chosen, has := pickForCategory(qp.Category)
			if !has {
				break
			}
			toAdd = append(toAdd, buildDynamicBotAuctionOffer(
				m.rng, sellerID, botName, chosen, n,
				m.catTrends[chosen.Category], m.templateTrendLocked(chosen.Template), nowSec, m.tickSeq,
			))
			botTemplates[chosen.Template]++
			catCounts[auctionCategoryTop(chosen.Category)]++
			leafCatCounts[chosen.Category]++
		}
	}

	// Top-up pass: if some categories had empty pools, distribute remaining target round-robin across populated categories.
	var populatedCats []uint16
	for _, qp := range quotas {
		if len(m.catalog.lists[qp.Category]) > 0 {
			populatedCats = append(populatedCats, qp.Category)
		}
	}
	for rr := 0; len(populatedCats) > 0 && activeBotCount+len(toAdd) < targetListings && totalOffers+len(toAdd) < effectiveMarketLimit-64; rr++ {
		cat := populatedCats[rr%len(populatedCats)]
		sellerID, botName, ok := pickBot()
		if !ok {
			break
		}
		chosen, has := pickForCategory(cat)
		if !has {
			continue
		}
		toAdd = append(toAdd, buildDynamicBotAuctionOffer(
			m.rng, sellerID, botName, chosen, rr,
			m.catTrends[chosen.Category], m.templateTrendLocked(chosen.Template), nowSec, m.tickSeq,
		))
		botTemplates[chosen.Template]++
		catCounts[auctionCategoryTop(chosen.Category)]++
		leafCatCounts[chosen.Category]++
	}

	m.lastTickAt = now
	if len(toDelete) == 0 && len(toAdd) == 0 {
		return 0, nil
	}
	_, added, err := m.store.ReplaceBotAuctionOffersBatch(ctx, toDelete, toAdd, effectiveMarketLimit, botSellerLimit)
	return added, err
}

func aiBotMerchantName(idx int) string {
	names := generateRandomAINames(1, auctionBotSellerCount)
	if len(names) == 0 {
		return "Adventurer01"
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
