package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/db100"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	adventureClubTable = "adventure_club_v224"

	// PVF etc/adventurersystem/adventurersystem2018.etc constants.
	adventureMaxLevel              uint32 = 50
	adventureExpRate                      = 0.30
	adventureHonorCrystalShopIdx   byte   = 0
	adventureCoinShopIdx           byte   = 3
	adventureHonorCrystalMaxPoints uint32 = 250
	adventureHonorCrystalExpUnit   uint32 = 15_000_000
	adventureCoinMaxPoints         uint32 = 10_000
	adventureCoinPerDungeonClear   uint32 = 20

	adventureCapsuleExpPerUnit uint64 = 58_457_475
	adventureCapsuleMaxCount   uint64 = 20
	adventureCapsuleGrantExp   uint64 = 5_000_000
	adventureCapsuleMinLevel   byte   = 50
	adventureCapsuleMaxLevel   byte   = 100
)

// Exact 1-indexed EXP table from PVF etc/adventurersystem/adventurersystem2018.etc
// [adventure exp table]: entry N is the EXP required to advance from level N-1 to N.
var adventureExpTable = [61]uint64{
	0, // unused index 0
	0,
	500_000_000,
	530_000_000,
	561_800_000,
	595_508_000,
	631_238_480,
	669_112_788,
	709_259_556,
	751_815_129,
	796_924_037,
	844_739_479,
	895_423_848,
	949_149_279,
	1_006_098_235,
	1_066_464_130,
	1_130_451_977,
	1_198_279_096,
	1_270_175_842,
	1_346_386_392,
	1_427_169_576,
	1_512_799_751,
	1_603_567_736,
	1_699_781_800,
	1_801_768_708,
	1_909_874_830,
	2_024_467_320,
	2_145_935_359,
	2_274_691_481,
	2_411_172_970,
	2_555_843_348,
	2_709_193_949,
	2_871_745_586,
	3_044_050_321,
	3_226_693_340,
	3_420_294_941,
	9_616_082_053,
	17_603_507_941,
	27_587_790_301,
	39_568_929_133,
	51_550_067_965,
	63_531_206_797,
	75_512_345_629,
	87_493_484_461,
	99_474_623_293,
	111_455_762_125,
	123_436_900_957,
	135_418_039_789,
	147_399_178_621,
	159_380_317_453,
	171_361_456_285,
	185_070_372_788,
	199_876_002_611,
	215_866_082_820,
	233_135_369_445,
	251_786_199_001,
	271_929_094_921,
	293_683_422_515,
	317_178_096_316,
	342_552_344_021,
	369_956_531_543,
}

type adventureShopItem struct {
	ItemTemplate uint32
	MinClubLevel uint32
	Cost         uint32
	MaxBuy       uint32
}

// Exact shop catalog from PVF etc/adventurersystem/adventurersystem2018.etc:
// Shop 0 = Honor Crystal (骁勇结晶), Shop 3 = Adventure Coin (冒险硬币).
var adventureShopCatalog = map[byte]map[uint32]adventureShopItem{
	adventureHonorCrystalShopIdx: {
		10327304: {ItemTemplate: 10327304, MinClubLevel: 2, Cost: 1, MaxBuy: 20},
		10327296: {ItemTemplate: 10327296, MinClubLevel: 4, Cost: 2, MaxBuy: 17},
		10327297: {ItemTemplate: 10327297, MinClubLevel: 8, Cost: 5, MaxBuy: 12},
		10327298: {ItemTemplate: 10327298, MinClubLevel: 12, Cost: 8, MaxBuy: 5},
		10327299: {ItemTemplate: 10327299, MinClubLevel: 20, Cost: 50, MaxBuy: 5},
		10327300: {ItemTemplate: 10327300, MinClubLevel: 25, Cost: 70, MaxBuy: 2},
		10327301: {ItemTemplate: 10327301, MinClubLevel: 15, Cost: 100, MaxBuy: 1},
		10327302: {ItemTemplate: 10327302, MinClubLevel: 20, Cost: 150, MaxBuy: 1},
		10327303: {ItemTemplate: 10327303, MinClubLevel: 25, Cost: 200, MaxBuy: 1},
		10327316: {ItemTemplate: 10327316, MinClubLevel: 10, Cost: 20, MaxBuy: 20},
	},
	adventureCoinShopIdx: {
		10316361: {ItemTemplate: 10316361, MinClubLevel: 1, Cost: 100, MaxBuy: 150},
		10332974: {ItemTemplate: 10332974, MinClubLevel: 1, Cost: 60, MaxBuy: 10},
		10327351: {ItemTemplate: 10327351, MinClubLevel: 1, Cost: 250, MaxBuy: 3},
		10327352: {ItemTemplate: 10327352, MinClubLevel: 1, Cost: 900, MaxBuy: 1},
		10332975: {ItemTemplate: 10332975, MinClubLevel: 10, Cost: 100, MaxBuy: 10},
		10332977: {ItemTemplate: 10332977, MinClubLevel: 10, Cost: 250, MaxBuy: 2},
		10327353: {ItemTemplate: 10327353, MinClubLevel: 10, Cost: 400, MaxBuy: 5},
		10332976: {ItemTemplate: 10332976, MinClubLevel: 10, Cost: 210, MaxBuy: 10},
		10327350: {ItemTemplate: 10327350, MinClubLevel: 10, Cost: 1200, MaxBuy: 3},
		10099775: {ItemTemplate: 10099775, MinClubLevel: 15, Cost: 250, MaxBuy: 3},
		10332973: {ItemTemplate: 10332973, MinClubLevel: 15, Cost: 400, MaxBuy: 3},
		10319284: {ItemTemplate: 10319284, MinClubLevel: 10, Cost: 100, MaxBuy: 5},
	},
}

var defaultWeeklyDungeonCols = [5]byte{27, 26, 19, 22, 24}

const (
	adventureSpecialShopIdx     byte   = 2
	adventureChallengeCoinBonus uint32 = 50
	aradAdventureBattleCoins    uint32 = 40
	aradAdventureSubjugCoins    uint32 = 60
	aradAdventureExpedCoins     uint32 = 30
	aradAdventureSlotDurationS  uint32 = 60
)

// Special Shop (Gabriel's Secret Shop, Shop 2, NOTI 1884 / CMD 1803 / CMD 1804)
// items purchasable with Adventure Coins.
var adventureSpecialShopCatalog = []adventureShopItem{
	{ItemTemplate: 10327304, MinClubLevel: 1, Cost: 50, MaxBuy: 1},
	{ItemTemplate: 10332974, MinClubLevel: 1, Cost: 100, MaxBuy: 1},
	{ItemTemplate: 10327351, MinClubLevel: 1, Cost: 200, MaxBuy: 1},
}

// PVF aradadventure/conquer/conquer.lst & oculus.con / mtrangeofexile.con dungeon IDs and traits.
var (
	aradSubjugOculusDungeons = []uint32{30001, 30002, 30003, 30004, 30005, 30006, 30007}
	aradSubjugExileDungeons  = []uint32{30008, 30009, 30010, 30011, 30012, 30013, 30014}
)

const aradSubjugRewardRubyID uint32 = 10316361

// Exact US100 PVF subjugation reward specs from aradadventure/conquer/oculus.con
// and aradadventure/conquer/mtrangeofexile.con [dungeon info] columns 3..7:
//
//	BaseIDs[0]/BaseCounts[0]: guaranteed dungeon box
//	BaseIDs[1]/BaseCounts[1]: Adventure Ruby (10316361) x3/5/7/10
//	SpecialID/SpecialCount:   special subjugation reward box (rendered with SPECIAL frame at slot+0xa8/+0xac)
type aradSubjugRewardSpec struct {
	BaseIDs      [2]uint32
	BaseCounts   [2]uint32
	SpecialID    uint32
	SpecialCount uint32
}

var aradSubjugRewardsByDungeon = map[uint32]aradSubjugRewardSpec{
	// Oculus: The Sanctum of Resurrection (aradadventure/conquer/oculus.con)
	30001: {BaseIDs: [2]uint32{10318825, aradSubjugRewardRubyID}, BaseCounts: [2]uint32{1, 3}, SpecialID: 10318826, SpecialCount: 1},
	30002: {BaseIDs: [2]uint32{10318825, aradSubjugRewardRubyID}, BaseCounts: [2]uint32{1, 3}, SpecialID: 10318826, SpecialCount: 1},
	30003: {BaseIDs: [2]uint32{10318824, aradSubjugRewardRubyID}, BaseCounts: [2]uint32{1, 5}, SpecialID: 10318829, SpecialCount: 1},
	30004: {BaseIDs: [2]uint32{10318824, aradSubjugRewardRubyID}, BaseCounts: [2]uint32{1, 5}, SpecialID: 10318829, SpecialCount: 1},
	30005: {BaseIDs: [2]uint32{10318827, aradSubjugRewardRubyID}, BaseCounts: [2]uint32{1, 7}, SpecialID: 10318830, SpecialCount: 1},
	30006: {BaseIDs: [2]uint32{10318827, aradSubjugRewardRubyID}, BaseCounts: [2]uint32{1, 7}, SpecialID: 10318830, SpecialCount: 1},
	30007: {BaseIDs: [2]uint32{10318828, aradSubjugRewardRubyID}, BaseCounts: [2]uint32{1, 10}, SpecialID: 10318831, SpecialCount: 1},
	// The Exile Mountains (aradadventure/conquer/mtrangeofexile.con)
	30008: {BaseIDs: [2]uint32{10321117, aradSubjugRewardRubyID}, BaseCounts: [2]uint32{1, 3}, SpecialID: 10321121, SpecialCount: 1},
	30009: {BaseIDs: [2]uint32{10321117, aradSubjugRewardRubyID}, BaseCounts: [2]uint32{1, 3}, SpecialID: 10321121, SpecialCount: 1},
	30010: {BaseIDs: [2]uint32{10321118, aradSubjugRewardRubyID}, BaseCounts: [2]uint32{1, 5}, SpecialID: 10321122, SpecialCount: 1},
	30011: {BaseIDs: [2]uint32{10321118, aradSubjugRewardRubyID}, BaseCounts: [2]uint32{1, 5}, SpecialID: 10321122, SpecialCount: 1},
	30012: {BaseIDs: [2]uint32{10321119, aradSubjugRewardRubyID}, BaseCounts: [2]uint32{1, 7}, SpecialID: 10321123, SpecialCount: 1},
	30013: {BaseIDs: [2]uint32{10321119, aradSubjugRewardRubyID}, BaseCounts: [2]uint32{1, 7}, SpecialID: 10321123, SpecialCount: 1},
	30014: {BaseIDs: [2]uint32{10321120, aradSubjugRewardRubyID}, BaseCounts: [2]uint32{1, 10}, SpecialID: 10321124, SpecialCount: 1},
}

func aradSubjugSlotHasRewards(slot protocol.AradAdventureSlotState) bool {
	for i := 0; i < 3; i++ {
		if slot.BaseRewardIDs[i] != 0 && slot.BaseRewardCounts[i] != 0 {
			return true
		}
	}
	return slot.SpecialRewardID != 0 && slot.SpecialRewardCount != 0
}

func populateAradSubjugSlotRewards(slot *protocol.AradAdventureSlotState) {
	if slot == nil {
		return
	}
	spec, ok := aradSubjugRewardsByDungeon[slot.AreaID]
	if !ok {
		slot.BaseRewardIDs = [3]uint32{aradSubjugRewardRubyID, 0, 0}
		slot.BaseRewardCounts = [3]uint32{3, 0, 0}
		slot.SpecialRewardID = 0
		slot.SpecialRewardCount = 0
		return
	}
	slot.BaseRewardIDs = [3]uint32{spec.BaseIDs[0], spec.BaseIDs[1], 0}
	slot.BaseRewardCounts = [3]uint32{spec.BaseCounts[0], spec.BaseCounts[1], 0}
	slot.SpecialRewardID = spec.SpecialID
	slot.SpecialRewardCount = spec.SpecialCount
}

func clearAradSubjugSlotRewards(slot *protocol.AradAdventureSlotState) {
	if slot == nil {
		return
	}
	slot.BaseRewardIDs = [3]uint32{}
	slot.BaseRewardCounts = [3]uint32{}
	slot.SpecialRewardID = 0
	slot.SpecialRewardCount = 0
}

func collectAradSubjugSlotRewards(slot protocol.AradAdventureSlotState) [][2]uint32 {
	if !aradSubjugSlotHasRewards(slot) {
		populateAradSubjugSlotRewards(&slot)
	}
	out := make([][2]uint32, 0, 4)
	for i := 0; i < 3; i++ {
		if slot.BaseRewardIDs[i] != 0 && slot.BaseRewardCounts[i] != 0 {
			out = append(out, [2]uint32{slot.BaseRewardIDs[i], slot.BaseRewardCounts[i]})
		}
	}
	if slot.SpecialRewardID != 0 && slot.SpecialRewardCount != 0 {
		out = append(out, [2]uint32{slot.SpecialRewardID, slot.SpecialRewardCount})
	}
	return out
}

// PVF etc/adventurersystem/adventurersystem2018.etc [masteryIcon rule set]:
// mastery index 0..6 -> (threshold, iconID) pairs ascending.
type masteryRule struct {
	Threshold uint32
	IconID    uint32
}

var adventureMasteryRules = [7][]masteryRule{
	0: {{1, 0}, {1000, 1}, {100000, 2}, {1000000, 3}},
	1: {{1, 4}, {10, 5}, {100, 6}, {1000, 7}},
	2: {{1, 8}, {20, 9}, {100, 10}, {300, 11}},
	3: {{1, 12}, {20, 13}, {100, 14}, {300, 15}},
	4: {{1, 16}, {20, 17}, {100, 18}, {300, 19}},
	5: {{1, 20}, {20, 21}, {100, 22}, {300, 23}},
	6: {{1, 24}, {20, 25}, {100, 26}, {300, 27}},
}

type persistedAdventureClub struct {
	Initialized          bool                                      `json:"initialized"`
	ClubName             string                                    `json:"club_name,omitempty"`
	ClubNameRaw          []byte                                    `json:"club_name_raw,omitempty"`
	ClubLevel            uint32                                    `json:"club_level"`
	ClubExp              uint64                                    `json:"club_exp"`
	LastLoginDay         string                                    `json:"last_login_day,omitempty"`
	ConsecutiveLoginDays uint32                                    `json:"consecutive_login_days"`
	ContentMastery       [7]uint32                                 `json:"content_mastery,omitempty"`
	HonorCrystals        uint32                                    `json:"honor_crystals"`
	HonorCrystalExp      uint32                                    `json:"honor_crystal_exp"`
	AdventureCoins       uint32                                    `json:"adventure_coins"`
	AdventureCoinExp     uint32                                    `json:"adventure_coin_exp"`
	MonthKey             string                                    `json:"month_key,omitempty"`
	Purchases            map[uint32]uint32                         `json:"purchases,omitempty"`
	SpecialShopPurchases map[uint32]uint32                         `json:"special_shop_purchases,omitempty"`
	Markers              [protocol.AdventureMarkerMaxSlots][3]byte `json:"markers,omitempty"`
	GrowthCapsuleExp     uint64                                    `json:"growth_capsule_exp"`
	GrowthCapsuleClaimed uint32                                    `json:"growth_capsule_claimed"`
	WeekKey              string                                    `json:"week_key,omitempty"`
	WeeklyDungeonCols    [5]byte                                   `json:"weekly_dungeon_cols,omitempty"`
	WeeklyClears         map[byte]uint32                           `json:"weekly_clears,omitempty"`
	WeeklyClearsByChar   map[int64]map[byte]uint32                 `json:"weekly_clears_by_char,omitempty"`
	CharOrder            []string                                  `json:"char_order,omitempty"`
	// Legacy provisional fields: preserved on save, not used as COS progress.
	AchievementPoints         uint32                               `json:"achievement_points"`
	AchievementStage          uint32                               `json:"achievement_stage"`
	ClaimedAchievements       map[uint32]uint32                    `json:"claimed_achievements,omitempty"`
	ClaimedChallenges         map[uint32]uint32                    `json:"claimed_challenges,omitempty"`
	MainChallengeID           uint32                               `json:"main_challenge_id"`
	SquadRaw                  []byte                               `json:"squad_raw,omitempty"`
	SquadCharIDs              []int64                              `json:"squad_char_ids,omitempty"`
	SquadCharSlots            []protocol.SquadSlot                 `json:"squad_char_slots,omitempty"`
	SquadAPCSlots             []protocol.SquadSlot                 `json:"squad_apc_slots,omitempty"`
	AradTabs                  [2]protocol.AradAdventureTabState    `json:"arad_tabs,omitempty"`
	AradFormation             []byte                               `json:"arad_formation,omitempty"`
	AradMercRecruits          map[uint32]string                    `json:"arad_merc_recruits,omitempty"`
	AradMercs                 []persistedAradMerc                  `json:"arad_mercs,omitempty"`
	AradNextMercUID           uint32                               `json:"arad_next_merc_uid,omitempty"`
	AradGrowCapsules          uint32                               `json:"arad_grow_capsules,omitempty"`
	AradWeeklyGoldSummonCount uint32                               `json:"arad_weekly_gold_summon_count,omitempty"`
	AradFirstFreeSummonUsed   bool                                 `json:"arad_first_free_summon_used,omitempty"`
	AradTutorialDone          bool                                 `json:"arad_tutorial_done"`
	AradTotalRuns             uint32                               `json:"arad_total_runs"`
	AradDayKey                string                               `json:"arad_day_key,omitempty"`
	AradLimitRegionID         uint32                               `json:"arad_limit_region_id,omitempty"`
	AradLimitDailyCleared     uint32                               `json:"arad_limit_daily_cleared,omitempty"`
	AradNormalClearStages     [8]uint32                            `json:"arad_normal_clear_stages,omitempty"`
	AradHardClearStages       [8]uint32                            `json:"arad_hard_clear_stages,omitempty"`
	AradActiveBattleRegion    uint32                               `json:"arad_active_battle_region,omitempty"`
	AradActiveBattleDungeon   uint32                               `json:"arad_active_battle_dungeon,omitempty"`
	AradActiveBattleStartUnix uint32                               `json:"arad_active_battle_start_unix,omitempty"`
	AradActiveConquerTab      uint32                               `json:"arad_active_conquer_tab,omitempty"`
	AradSubjugWeeklyUsed      map[uint32]uint32                    `json:"arad_subjug_weekly_used,omitempty"`
	AradAbilityLevels         [4]uint32                            `json:"arad_ability_levels,omitempty"`
	AradPresets               [][]byte                             `json:"arad_presets,omitempty"`
	AradCharOverrides         map[uint32]persistedAradCharOverride `json:"arad_char_overrides,omitempty"`
	SpecialShopDismissed      bool                                 `json:"special_shop_dismissed,omitempty"`
	SpecialShopDayKey         string                               `json:"special_shop_day_key,omitempty"`
	AradDailyRewardDayKey     string                               `json:"arad_daily_reward_day_key,omitempty"`
	LegacyExpedClaimDayKey    string                               `json:"legacy_exped_claim_day_key,omitempty"`
}

type persistedAradCharOverride struct {
	Level       uint32 `json:"level,omitempty"`
	Exp         uint32 `json:"exp,omitempty"`
	BonusPower  uint32 `json:"bonus_power,omitempty"`
	PromoteTier uint32 `json:"promote_tier,omitempty"`
}

type persistedAradMerc struct {
	UID         uint32 `json:"uid"`
	Job         int8   `json:"job"`
	GrowType    int8   `json:"grow_type"`
	Grade       uint32 `json:"grade"`
	Level       uint32 `json:"level"`
	Exp         uint32 `json:"exp,omitempty"`
	Power       uint32 `json:"power,omitempty"`
	PromoteTier uint32 `json:"promote_tier,omitempty"`
	Name        string `json:"name,omitempty"`
}

// Exact US100 Script.pvf aradadventure/aradadvinfo.evt [mercenary] and [grow capsule] constants.
const (
	aradMercWeeklyGoldLimit    uint32 = 1
	aradMercGoldSummonCost     uint32 = 100000
	aradMercGrowCapsuleCap     uint32 = 10000
	aradMercGrowCapsuleBlockAt uint32 = 9869 // 0x268d client guard @ 0x141222abd

	aradAdvMaxLevel       uint32 = 50
	aradAdvGrowCapsuleExp uint32 = 50_000 // PVF aradadventure/aradadvinfo.evt [grow capsule] [exp]
	aradAdvLevelAntievil  uint32 = 10     // PVF aradadventure/aradadvinfo.evt [level antievil]
	aradAdvGradeAdventure uint32 = 4      // PVF aradadventure/etc/exp_table.etc [adventure]
)

// Exact US100 PVF aradadventure/aradadvinfo.evt [level reward] table:
// Milestones 10, 20, 30, 40, 50; Adventure Coin (10316360) awards by grade 0..4.
var (
	aradAdvLevelRewardMilestones = [5]uint32{10, 20, 30, 40, 50}
	aradAdvLevelRewardCoins      = [5]uint32{50, 100, 150, 200, 200}
)

func aradNormalizeRewardedLevel(raw uint32) uint32 {
	if raw >= aradAdvMaxLevel {
		return aradAdvMaxLevel
	}
	return (raw / 10) * 10
}

func aradNextLevelReward(grade, level, rewardedLevel uint32) (milestone, coins uint32) {
	cur := aradNormalizeRewardedLevel(rewardedLevel)
	lv := aradClampLevel(level)
	for _, m := range aradAdvLevelRewardMilestones {
		if m > cur && lv >= m {
			return m, aradAdvLevelRewardCoins[aradClampGrade(grade)]
		}
	}
	return 0, 0
}

// Exact cumulative EXP table from US100 Script.pvf aradadventure/etc/exp_table.etc.
// DFO.exe Window 0x7f6 (0x14010c130) indexes table[Grade][Level-1] with max level 50:
// Grade 0=[one star], 1=[two star], 2=[three star], 3=[special], 4=[adventure].
var aradAdventureExpTable = [5][50]uint32{
	{
		0, 11560, 27434, 47621, 72122, 100936, 134064, 171505, 213260, 259328,
		308006, 359295, 413194, 469704, 528823, 590553, 654893, 721844, 791404, 863575,
		938356, 1015748, 1095749, 1178361, 1263584, 1351416, 1441859, 1534912, 1630575, 1728848,
		1834228, 1946713, 2066304, 2193001, 2326804, 2467712, 2615727, 2770847, 2933073, 3102405,
		3278842, 3462386, 3653036, 3850791, 4055652, 4267619, 4486691, 4712870, 4946154, 5186544,
	},
	{
		0, 20230, 48009, 83337, 126213, 176638, 234611, 300133, 373204, 453823,
		539011, 628766, 723089, 821981, 925440, 1033467, 1146063, 1263226, 1384957, 1511256,
		1642123, 1777558, 1917561, 2062132, 2211271, 2364978, 2523253, 2686095, 2853506, 3025484,
		3209899, 3406748, 3616032, 3837752, 4071907, 4318496, 4577522, 4848982, 5132878, 5429208,
		5737974, 6059175, 6392812, 6738884, 7097390, 7468333, 7851709, 8247522, 8655770, 9076452,
	},
	{
		0, 28900, 68584, 119052, 180303, 252339, 335158, 428761, 533148, 648318,
		770015, 898237, 1032984, 1174258, 1322057, 1476381, 1637232, 1804608, 1978509, 2158936,
		2345889, 2539368, 2739372, 2945902, 3158958, 3378539, 3604646, 3837278, 4076437, 4322120,
		4585569, 4866782, 5165760, 5482502, 5817009, 6169280, 6539316, 6927116, 7332682, 7756011,
		8197105, 8655964, 9132588, 9626976, 10139128, 10669046, 11216727, 11782174, 12365385, 12966360,
	},
	{
		0, 34680, 82301, 142863, 216364, 302807, 402190, 514514, 639778, 777982,
		924018, 1077885, 1239581, 1409110, 1586469, 1771658, 1964679, 2165530, 2374211, 2590724,
		2815067, 3047242, 3287247, 3535083, 3790750, 4054247, 4325576, 4604734, 4891725, 5186544,
		5502683, 5840139, 6198912, 6579003, 6980411, 7403136, 7847180, 8312540, 8799219, 9307214,
		9836526, 10387157, 10959106, 11552372, 12166954, 12802856, 13460073, 14138609, 14838462, 15559632,
	},
	{
		0, 28900, 68584, 119052, 180303, 252339, 335158, 428761, 533148, 648318,
		770015, 898237, 1032984, 1174258, 1322057, 1476381, 1637232, 1804608, 1978509, 2158936,
		2345889, 2539368, 2739372, 2945902, 3158958, 3378539, 3604646, 3837278, 4076437, 4322120,
		4585569, 4866782, 5165760, 5482502, 5817009, 6169280, 6539316, 6927116, 7332682, 7756011,
		8197105, 8655964, 9132588, 9626976, 10139128, 10669046, 11216727, 11782174, 12365385, 12966360,
	},
}

func aradClampGrade(grade uint32) uint32 {
	if grade >= uint32(len(aradAdventureExpTable)) {
		return aradAdvGradeAdventure
	}
	return grade
}

func aradClampLevel(lv uint32) uint32 {
	if lv < 1 {
		return 1
	}
	if lv > aradAdvMaxLevel {
		return aradAdvMaxLevel
	}
	return lv
}

func aradExpForLevel(grade, lv uint32) uint32 {
	return aradAdventureExpTable[aradClampGrade(grade)][aradClampLevel(lv)-1]
}

func aradLevelForExp(grade, exp uint32) uint32 {
	row := aradAdventureExpTable[aradClampGrade(grade)]
	lv := uint32(1)
	for i := 1; i < len(row); i++ {
		if exp < row[i] {
			break
		}
		lv = uint32(i + 1)
	}
	return lv
}

func aradNormalizeLevelExp(grade, lv, exp uint32) (uint32, uint32) {
	lv = aradClampLevel(lv)
	minExp := aradExpForLevel(grade, lv)
	maxExp := aradExpForLevel(grade, aradAdvMaxLevel)
	if exp < minExp {
		exp = minExp
	} else if exp > maxExp {
		exp = maxExp
	}
	lv = aradLevelForExp(grade, exp)
	return lv, exp
}

func aradApplyGrowCapsules(grade, lv, exp, requested, available uint32) (newLv, newExp, used, gainedLevels uint32) {
	lv, exp = aradNormalizeLevelExp(grade, lv, exp)
	maxExp := aradExpForLevel(grade, aradAdvMaxLevel)
	if lv >= aradAdvMaxLevel || exp >= maxExp || requested == 0 || available == 0 {
		return lv, exp, 0, 0
	}
	rem := maxExp - exp
	need := (rem + aradAdvGrowCapsuleExp - 1) / aradAdvGrowCapsuleExp
	used = requested
	if available < used {
		used = available
	}
	if need < used {
		used = need
	}
	if used == 0 {
		return lv, exp, 0, 0
	}
	sum := uint64(exp) + uint64(used)*uint64(aradAdvGrowCapsuleExp)
	if sum > uint64(maxExp) {
		newExp = maxExp
	} else {
		newExp = uint32(sum)
	}
	newLv = aradLevelForExp(grade, newExp)
	if newLv > lv {
		gainedLevels = newLv - lv
	}
	return newLv, newExp, used, gainedLevels
}

var (
	aradMercGradeRates        = [4]uint32{8100, 1720, 150, 30}
	aradMercGradeAntievil     = [4]uint32{6127, 8918, 11990, 14970}
	aradMercDuplicateCapsules = [4]uint32{1, 4, 8, 12}
	aradMercSummonTicketIDs   = []uint32{50080946, 50051939, 10316892, 10316385}
	aradMercSummonRubyIDs     = []uint32{10316361, 10316410}
)

type aradMercDef struct {
	ID       uint32
	Job      int8
	GrowType int8
}

// Exact 63 mercenary (ID, Job, GrowType) classes from US100 Script.pvf
// (aradadventure/activescript.lst & activeobject/character/normal/*.evt).
var aradMercPool = []aradMercDef{
	{ID: 0, Job: 0, GrowType: 1},   // swordman_weaponmaster
	{ID: 1, Job: 0, GrowType: 2},   // swordman_draklord
	{ID: 2, Job: 0, GrowType: 3},   // swordman_bloodevil
	{ID: 3, Job: 0, GrowType: 4},   // swordman_asura
	{ID: 4, Job: 0, GrowType: 5},   // swordman_swordghost
	{ID: 5, Job: 11, GrowType: 1},  // atswordman_majesty
	{ID: 6, Job: 11, GrowType: 2},  // atswordman_nemesis
	{ID: 7, Job: 11, GrowType: 3},  // atswordman_deicide
	{ID: 8, Job: 11, GrowType: 4},  // atswordman_vagabond
	{ID: 9, Job: 7, GrowType: 1},   // atfighter_nenmaster
	{ID: 10, Job: 7, GrowType: 2},  // atfighter_striker
	{ID: 11, Job: 7, GrowType: 3},  // atfighter_street
	{ID: 12, Job: 7, GrowType: 4},  // atfighter_grab
	{ID: 13, Job: 1, GrowType: 1},  // fighter_nenmaster
	{ID: 14, Job: 1, GrowType: 2},  // fighter_striker
	{ID: 15, Job: 1, GrowType: 3},  // fighter_street
	{ID: 16, Job: 1, GrowType: 4},  // fighter_grab
	{ID: 17, Job: 2, GrowType: 1},  // gunner_raven
	{ID: 18, Job: 2, GrowType: 2},  // gunner_destroyer
	{ID: 19, Job: 2, GrowType: 3},  // gunner_prime
	{ID: 20, Job: 2, GrowType: 4},  // gunner_commander
	{ID: 21, Job: 5, GrowType: 1},  // atgunner_crimsonrose
	{ID: 22, Job: 5, GrowType: 2},  // atgunner_stormtrooper
	{ID: 23, Job: 5, GrowType: 3},  // atgunner_optimus
	{ID: 24, Job: 5, GrowType: 4},  // atgunner_freyja
	{ID: 25, Job: 8, GrowType: 1},  // atmage_elemental
	{ID: 26, Job: 8, GrowType: 2},  // atmage_glacial
	{ID: 27, Job: 8, GrowType: 3},  // atmage_blood
	{ID: 28, Job: 8, GrowType: 4},  // atmage_wind
	{ID: 29, Job: 8, GrowType: 5},  // atmage_dimention
	{ID: 30, Job: 3, GrowType: 1},  // mage_elemental
	{ID: 31, Job: 3, GrowType: 2},  // mage_summon
	{ID: 32, Job: 3, GrowType: 3},  // mage_battle
	{ID: 33, Job: 3, GrowType: 4},  // mage_witch
	{ID: 34, Job: 3, GrowType: 5},  // mage_hekate
	{ID: 35, Job: 4, GrowType: 1},  // priest_saint
	{ID: 36, Job: 4, GrowType: 2},  // priest_justice
	{ID: 37, Job: 4, GrowType: 3},  // priest_exorcist
	{ID: 38, Job: 4, GrowType: 4},  // priest_avenger
	{ID: 39, Job: 14, GrowType: 1}, // atpriest_seraphim
	{ID: 40, Job: 14, GrowType: 2}, // atpriest_inferno
	{ID: 41, Job: 14, GrowType: 3}, // atpriest_shaman
	{ID: 42, Job: 14, GrowType: 4}, // atpriest_redeemer
	{ID: 43, Job: 6, GrowType: 1},  // thief_logue
	{ID: 44, Job: 6, GrowType: 2},  // thief_necro
	{ID: 45, Job: 6, GrowType: 3},  // thief_kuno
	{ID: 46, Job: 6, GrowType: 4},  // thief_shadow
	{ID: 47, Job: 12, GrowType: 1}, // knight_gaia
	{ID: 48, Job: 12, GrowType: 2}, // knight_devilqueen
	{ID: 49, Job: 12, GrowType: 3}, // knight_savior
	{ID: 50, Job: 12, GrowType: 4}, // knight_dreadnought
	{ID: 51, Job: 13, GrowType: 1}, // lancer_vanguard
	{ID: 52, Job: 13, GrowType: 2}, // lancer_duelist
	{ID: 53, Job: 13, GrowType: 3}, // lancer_dragonian
	{ID: 54, Job: 13, GrowType: 4}, // lancer_dark
	{ID: 55, Job: 15, GrowType: 1}, // gunblader_godfather
	{ID: 56, Job: 15, GrowType: 2}, // gunblader_requiem
	{ID: 57, Job: 15, GrowType: 3}, // gunblader_untouchable
	{ID: 58, Job: 15, GrowType: 4}, // gunblader_pathfinder
	{ID: 59, Job: 10, GrowType: 1}, // creator
	{ID: 60, Job: 9, GrowType: 1},  // darknight
	{ID: 61, Job: 11, GrowType: 5}, // atswordman_blade
	{ID: 62, Job: 2, GrowType: 5},  // gunner_assault
}

func isAdventureCommand(id uint16) bool {
	switch id {
	case protocol.CmdAdventureOverview,
		protocol.CmdAdventureShopBuy,
		protocol.CmdAdventureClubNameSet,
		protocol.CmdAdventureClubNameValidate,
		protocol.CmdAdventureCollectionQuery,
		protocol.CmdAdventureCollectionUpdate,
		protocol.CmdAdventureCollectionClear,
		protocol.CmdAdventureCapsuleClaim,
		protocol.CmdAdventureSpecialShopBuy,
		protocol.CmdAdventureSpecialShopQuery,
		protocol.CmdAdventureCharOrder,
		protocol.CmdAdventureWeeklyConfig,
		protocol.CmdSquadSave,
		protocol.CmdSquadQuery,
		protocol.CmdAdventureAchievementClaim,
		protocol.CmdAdventureMainChallengeSet,
		protocol.CmdAradAdventureBattleStart,
		protocol.CmdAradAdventureBattleClaim,
		protocol.CmdAradAdventurePartySet,
		protocol.CmdAradAdventureFormation,
		protocol.CmdAradAdventureMercRecruit,
		protocol.CmdAradAdventureModeToggle,
		protocol.CmdAradAdventureAction1,
		protocol.CmdAradAdventureAction2,
		protocol.CmdAradAdventureRewardClaim,
		protocol.CmdAradAdventureTutorial,
		protocol.CmdAradAdventureSubjugDispatch,
		protocol.CmdAradAdventureSubjugStop,
		protocol.CmdAradAdventureSubjugClaim,
		protocol.CmdAradAdventureSubjugStart,
		protocol.CmdAradAdventureSync,
		protocol.CmdAdventureExpeditionSet,
		protocol.CmdAdventureExpeditionRun,
		protocol.CmdAdventureExpeditionAct,
		protocol.CmdAdventureExpeditionEnd,
		protocol.CmdAdventureExpeditionSync:
		return true
	}
	return false
}

func isSelectScreenAdventureCommand(id uint16) bool {
	switch id {
	case protocol.CmdAdventureOverview,
		protocol.CmdAdventureClubNameSet,
		protocol.CmdAdventureClubNameValidate:
		return true
	}
	return false
}

// trimClubNameWire removes leading/trailing ASCII whitespace and NUL padding without
// rewriting raw non-UTF-8 MBCS (e.g. GBK) byte sequences emitted by DFO.exe.
func trimClubNameWire(raw string) string {
	return string(bytes.Trim([]byte(raw), " \t\r\n\x00"))
}

func adventureClubKey(account int64) string {
	return strconv.FormatInt(account, 10)
}

// adventureMonthKey implements the Explorer Club monthly reset rule:
// resets on the 1st of every month at 06:00.
func adventureMonthKey(now time.Time) string {
	if now.IsZero() {
		now = time.Now()
	}
	if now.Day() == 1 && now.Hour() < 6 {
		return now.AddDate(0, -1, 0).Format("2006-01")
	}
	return now.Format("2006-01")
}

func adventureNextLevelExp(level uint32) uint64 {
	if level >= adventureMaxLevel {
		return 0
	}
	next := int(level) + 1
	if next < 2 {
		next = 2
	}
	if next >= len(adventureExpTable) {
		return adventureExpTable[len(adventureExpTable)-1]
	}
	return adventureExpTable[next]
}

// addAdventureClubExp adds EXP to ClubLevel/ClubExp using the PVF per-level table.
func addAdventureClubExp(level uint32, exp, gain uint64) (uint32, uint64) {
	if level == 0 {
		level = 1
	}
	if level >= adventureMaxLevel {
		return adventureMaxLevel, 0
	}
	exp += gain
	for level < adventureMaxLevel {
		need := adventureNextLevelExp(level)
		if need == 0 || exp < need {
			break
		}
		exp -= need
		level++
	}
	if level >= adventureMaxLevel {
		return adventureMaxLevel, 0
	}
	return level, exp
}

func accountCreatedDateYYYYMMDD(store *storage.Store, account int64, now time.Time) uint32 {
	if now.IsZero() {
		now = time.Now()
	}
	if store != nil {
		var acct struct {
			Created json.RawMessage `json:"created_at"`
		}
		if ok, err := store.Database().Get("accounts", strconv.FormatInt(account, 10), &acct); err == nil && ok && len(acct.Created) > 0 {
			var t time.Time
			if json.Unmarshal(acct.Created, &t) == nil && !t.IsZero() {
				y, m, d := t.In(now.Location()).Date()
				return uint32(y*10000 + int(m)*100 + d)
			}
			var s string
			if json.Unmarshal(acct.Created, &s) == nil && s != "" {
				for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05.999999999-07:00", "2006-01-02 15:04:05", "2006-01-02"} {
					if parsed, perr := time.Parse(layout, s); perr == nil {
						y, m, d := parsed.In(now.Location()).Date()
						return uint32(y*10000 + int(m)*100 + d)
					}
				}
			}
		}
	}
	y, m, d := now.Date()
	return uint32(y*10000 + int(m)*100 + d)
}

func buildAdventureCollection(ctx context.Context, store *storage.Store, account int64) ([]protocol.AdventureCollectionEntry, []storage.Character) {
	if store == nil {
		return nil, nil
	}
	chars, err := store.Characters(ctx, account)
	if err != nil || len(chars) == 0 {
		return nil, chars
	}
	best := make(map[protocol.AdventureCollectionClass]protocol.AdventureCollectionEntry, len(chars))
	for _, ch := range chars {
		entry, ok := collectionEntry(ch)
		if !ok {
			continue
		}
		k := collectionClass(entry)
		prev, exists := best[k]
		if !exists ||
			entry.Level > prev.Level ||
			(entry.Level == prev.Level && entry.Awakening > prev.Awakening) ||
			(entry.Level == prev.Level && entry.Awakening == prev.Awakening && entry.CharID < prev.CharID) {
			best[k] = entry
		}
	}
	out := make([]protocol.AdventureCollectionEntry, 0, len(best))
	for _, e := range best {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Job != out[j].Job {
			return out[i].Job < out[j].Job
		}
		if out[i].GrowType != out[j].GrowType {
			return out[i].GrowType < out[j].GrowType
		}
		return out[i].CharID < out[j].CharID
	})
	return out, chars
}

// adventureClubLevelExpLess compares (level, exp) lexicographically.
func adventureClubLevelExpLess(lvA uint32, expA uint64, lvB uint32, expB uint64) bool {
	return lvA < lvB || (lvA == lvB && expA < expB)
}

// adventureClubLevelDeltaRawExp returns the cumulative raw Club EXP contribution
// for character levels (oldLv+1..newLv), matching seedAdventureClubFromChars.
func adventureClubLevelDeltaRawExp(oldLv, newLv byte) uint64 {
	if newLv <= oldLv {
		return 0
	}
	start := uint64(oldLv) + 1
	if start < 2 {
		start = 2
	}
	var sum uint64
	for lv := start; lv <= uint64(newLv); lv++ {
		sum += lv * lv * 20_000
	}
	return sum
}

// seedAdventureClubFromChars computes initial Explorer Club progress from
// existing characters on first initialization so pre-existing high-level
// accounts start with an authentic Club Level instead of Lv 1 / 0%.
func seedAdventureClubFromChars(chars []storage.Character) (level uint32, exp uint64, crystals uint32) {
	var totalExp uint64
	var maxLv byte
	for _, ch := range chars {
		var st character.State
		_ = json.Unmarshal(ch.State, &st)
		if st.Level > maxLv {
			maxLv = st.Level
		}
		if st.Level <= 1 {
			continue
		}
		// Cumulative historical club EXP contribution from levels 2..st.Level.
		// A single Lv.100 character contributes ~6.7B club EXP -> Club Lv 11.
		for lv := uint64(2); lv <= uint64(st.Level); lv++ {
			totalExp += lv * lv * 20_000
		}
	}
	level, exp = addAdventureClubExp(1, 0, totalExp)
	if maxLv >= 10 {
		crystals = uint32(maxLv) / 2
		if crystals > adventureHonorCrystalMaxPoints {
			crystals = adventureHonorCrystalMaxPoints
		}
	}
	return level, exp, crystals
}

// adventureDayKey implements the daily 06:00 reset rule.
func adventureDayKey(now time.Time) string {
	if now.IsZero() {
		now = time.Now()
	}
	return now.Add(-6 * time.Hour).Format("2006-01-02")
}

// adventureWeekKey implements the Thursday 06:00 weekly reset rule
// (PVF aradadventure/etc/dungeon_enterance.etc [reset day] 4).
func adventureWeekKey(now time.Time) string {
	if now.IsZero() {
		now = time.Now()
	}
	shifted := now.Add(-6 * time.Hour)
	// Shift so Thursday is day 0 of the week.
	offset := (int(shifted.Weekday()) - int(time.Thursday) + 7) % 7
	thu := shifted.AddDate(0, 0, -offset)
	return thu.Format("2006-01-02")
}

// updateConsecutiveLogin updates the account's consecutive login day streak
// using DNF's unified 06:00 daily reset boundary.
func updateConsecutiveLogin(st *persistedAdventureClub, now time.Time) bool {
	if st == nil {
		return false
	}
	if now.IsZero() {
		now = time.Now()
	}
	today := adventureDayKey(now)
	if st.LastLoginDay == today {
		if st.ConsecutiveLoginDays == 0 {
			st.ConsecutiveLoginDays = 1
			return true
		}
		return false
	}
	yesterday := adventureDayKey(now.Add(-24 * time.Hour))
	if st.LastLoginDay == yesterday && st.ConsecutiveLoginDays > 0 {
		st.ConsecutiveLoginDays++
	} else {
		st.ConsecutiveLoginDays = 1
	}
	st.LastLoginDay = today
	return true
}

// computeHonorRankID evaluates the highest Content Mastery badge icon ID from
// PVF etc/adventurersystem/adventurersystem2018.etc [masteryIcon rule set].
func computeHonorRankID(mastery [7]uint32) uint32 {
	var bestTier int
	var bestIcon uint32
	for idx := 0; idx < 7; idx++ {
		val := mastery[idx]
		if val == 0 {
			continue
		}
		for tier, r := range adventureMasteryRules[idx] {
			if val >= r.Threshold && tier+1 >= bestTier {
				bestTier = tier + 1
				bestIcon = r.IconID + 1
			}
		}
	}
	return bestIcon
}

func defaultAradSubjugTraits(dungeonID uint32, isBoss bool) [5]uint32 {
	base := dungeonID - 30001
	t0 := uint32(1 + (base % 14))
	t1 := uint32(15 + (base % 5))
	t2 := uint32(20 + (base % 4))
	if isBoss {
		return [5]uint32{t0, t1, t2, uint32(1 + ((base + 3) % 14)), uint32(15 + ((base + 2) % 5))}
	}
	return [5]uint32{t0, t1, t2, 0, 0}
}

func aradSubjugCapInfo(dungeonID uint32) (capKey uint32, maxCap uint32, isBoss bool) {
	switch {
	case dungeonID >= 30001 && dungeonID <= 30006:
		return 30001, 8, false
	case dungeonID == 30007:
		return 30007, 1, true
	case dungeonID >= 30008 && dungeonID <= 30013:
		return 30008, 8, false
	case dungeonID == 30014:
		return 30014, 1, true
	default:
		return 0, 0, false
	}
}

func activeConquerTab(st persistedAdventureClub) uint32 {
	for t := 0; t < 2; t++ {
		tabID := st.AradTabs[t].TabID
		if tabID != 1 && tabID != 2 {
			tabID = uint32(t + 1)
		}
		for s := 0; s < protocol.AradAdventureSlotsPerTab; s++ {
			if state := st.AradTabs[t].Slots[s].State; state == 1 || state == 2 {
				return tabID
			}
		}
	}
	return 0
}

func defaultAradAdventureTabs() [2]protocol.AradAdventureTabState {
	var tabs [2]protocol.AradAdventureTabState
	tabs[0].TabID = 1
	for i, dgn := range aradSubjugOculusDungeons {
		tabs[0].Slots[i] = protocol.AradAdventureSlotState{
			AreaID: dgn,
			Traits: defaultAradSubjugTraits(dgn, dgn == 30007),
		}
	}
	tabs[1].TabID = 2
	for i, dgn := range aradSubjugExileDungeons {
		tabs[1].Slots[i] = protocol.AradAdventureSlotState{
			AreaID: dgn,
			Traits: defaultAradSubjugTraits(dgn, dgn == 30014),
		}
	}
	return tabs
}

func ensureAradAdventureTabs(st *persistedAdventureClub) bool {
	if st == nil {
		return false
	}
	changed := false
	if st.AradTabs[0].TabID == 0 || st.AradTabs[1].TabID == 0 || st.AradTabs[0].Slots[0].AreaID < 30001 {
		st.AradTabs = defaultAradAdventureTabs()
		changed = true
	}
	if desired := activeConquerTab(*st); st.AradActiveConquerTab != desired {
		st.AradActiveConquerTab = desired
		changed = true
	}
	return changed
}

func advanceAradAdventureTimers(st *persistedAdventureClub, now time.Time) bool {
	if st == nil {
		return false
	}
	if now.IsZero() {
		now = time.Now()
	}
	nowUnix := uint32(now.Unix())
	changed := false
	for t := 0; t < 2; t++ {
		for s := 0; s < protocol.AradAdventureSlotsPerTab; s++ {
			slot := &st.AradTabs[t].Slots[s]
			if slot.State == 1 && slot.EndTime > 0 {
				if nowUnix >= slot.EndTime {
					slot.State = 2 // completed & claimable
					slot.RewardCnt = 0
					slot.Extra = slot.EndTime
					populateAradSubjugSlotRewards(slot)
					changed = true
				} else if slot.Extra == 0 || slot.RewardCnt != 0 {
					// Repair legacy running slots saved before 0x140fa3920 timer alignment
					// (previously RewardCnt=duration and Extra=0 yielded a huge negative remain -> 00:00:00).
					slot.RewardCnt = 0
					slot.Extra = slot.EndTime
					changed = true
				}
			} else if slot.State == 2 && !aradSubjugSlotHasRewards(*slot) {
				// Repair already-completed slots saved before reward fields (slot+0xa8..0xc7) were populated
				// so popupresult.xui displays real PVF item icons instead of default SPECIAL coin placeholders.
				populateAradSubjugSlotRewards(slot)
				changed = true
			}
		}
	}
	return changed
}

func buildAradAdventureMercEntries(st persistedAdventureClub, _ []protocol.AdventureCollectionEntry) [][2]uint32 {
	// PVF aradadventure/etc/dungeon_enterance.etc weekly used counts ([mgr+0x28f0]).
	// Client (0x140fa47c0) computes remaining = pvfCap - usedCount for keys 30001, 30007, 30008, 30014.
	used := func(key uint32) uint32 {
		if st.AradSubjugWeeklyUsed == nil {
			return 0
		}
		return st.AradSubjugWeeklyUsed[key]
	}
	return [][2]uint32{
		{30001, used(30001)},
		{30007, used(30007)},
		{30008, used(30008)},
		{30014, used(30014)},
	}
}

func buildAradAdventureMercListRecords(st persistedAdventureClub) []protocol.AradMercRecord {
	if len(st.AradMercs) == 0 {
		return nil
	}
	out := make([]protocol.AradMercRecord, 0, len(st.AradMercs))
	for _, m := range st.AradMercs {
		if m.UID == 0 {
			continue
		}
		grade := m.Grade
		if grade >= uint32(len(aradMercGradeAntievil)) {
			grade = uint32(len(aradMercGradeAntievil) - 1)
		}
		power := m.Power
		if power == 0 {
			power = aradMercGradeAntievil[grade]
		}
		lvl, exp := aradNormalizeLevelExp(grade, m.Level, m.Exp)
		name := m.Name
		if st.AradMercRecruits != nil {
			if renamed, ok := st.AradMercRecruits[m.UID]; ok && renamed != "" {
				name = renamed
			}
		}
		out = append(out, protocol.AradMercRecord{
			ServerFlag:  0,
			CharID:      0,
			MercUID:     m.UID,
			Name:        name,
			Grade:       grade,
			Job:         m.Job,
			GrowType:    m.GrowType,
			Level:       lvl,
			Exp:         exp,
			CombatPower: power,
			PromoteTier: aradNormalizeRewardedLevel(m.PromoteTier),
		})
	}
	return out
}

func aradAdventureServerID(w *worldSession) byte {
	if w != nil && w.channelCtx[0] != 0 {
		return w.channelCtx[0]
	}
	return 1
}

func aradAbilityTotalPoints(st persistedAdventureClub) uint32 {
	pts := st.ClubLevel * 4
	if pts < 10 {
		pts = 10
	}
	if pts > 160 {
		pts = 160
	}
	return pts
}

func buildAradAdventureAbilitiesPayload(st persistedAdventureClub) []byte {
	var levels [4]uint32
	var spent uint32
	for i := 0; i < 4; i++ {
		lv := st.AradAbilityLevels[i]
		if lv > protocol.AradAdventureAbilityMaxLevel {
			lv = protocol.AradAdventureAbilityMaxLevel
		}
		levels[i] = lv
		spent += lv
	}
	total := aradAbilityTotalPoints(st)
	var avail uint32
	if total > spent {
		avail = total - spent
	}
	return protocol.EncodeAradAdventureAbilities(avail, levels)
}

func ensureAradPresets(st *persistedAdventureClub) [][protocol.AradAdventurePresetSize]byte {
	count := 5
	if st != nil && len(st.AradPresets) > count {
		count = len(st.AradPresets)
	}
	if count > 10 {
		count = 10
	}
	out := make([][protocol.AradAdventurePresetSize]byte, count)
	for i := 0; i < count; i++ {
		if st != nil && i < len(st.AradPresets) {
			copy(out[i][:], st.AradPresets[i])
		}
		binary.LittleEndian.PutUint32(out[i][0:4], uint32(i))
		hasName := false
		for _, b := range out[i][4:25] {
			if b != 0 {
				hasName = true
				break
			}
		}
		if !hasName {
			defName := fmt.Sprintf("Preset %d", i+1)
			copy(out[i][4:24], defName)
		}
	}
	if st != nil {
		raw := make([][]byte, count)
		for i := 0; i < count; i++ {
			b := make([]byte, protocol.AradAdventurePresetSize)
			copy(b, out[i][:])
			raw[i] = b
		}
		st.AradPresets = raw
	}
	return out
}

func buildAradAdventurePresetsPayload(st persistedAdventureClub) []byte {
	return protocol.EncodeAradAdventurePresets(ensureAradPresets(&st))
}

func buildAradAdventureCharListRecords(ctx context.Context, store *storage.Store, account int64, serverID byte, eq *inventory.EquipmentCatalog, st persistedAdventureClub) []protocol.AradMercRecord {
	if store == nil {
		return nil
	}
	if serverID == 0 {
		serverID = 1
	}
	chars, err := store.Characters(ctx, account)
	if err != nil || len(chars) == 0 {
		return nil
	}
	chars = applyCharOrderToChars(chars, st.CharOrder)
	out := make([]protocol.AradMercRecord, 0, len(chars))
	for _, ch := range chars {
		var cs character.State
		_ = json.Unmarshal(ch.State, &cs)
		grow := int8(cs.Advancement)
		if (ch.Profession == 9 || ch.Profession == 10) && grow == 0 {
			grow = 1
		}
		if grow < 1 || grow > 5 {
			continue
		}
		rawLv := uint32(cs.Level)
		if rawLv == 0 {
			rawLv = 1
		}
		var powerGrade uint32
		switch {
		case rawLv >= 95 || cs.Awakening >= 2:
			powerGrade = 3
		case rawLv >= 75:
			powerGrade = 2
		case rawLv >= 50:
			powerGrade = 1
		default:
			powerGrade = 0
		}
		power := aradMercGradeAntievil[powerGrade]
		if rawLv*150 > power {
			power = rawLv * 150
		}
		if eq != nil {
			if fame := eq.AdventurerFame(ch.State); fame > power {
				power = fame
			}
		}
		lv := aradClampLevel(rawLv)
		var exp, promoteTier uint32
		if ov, ok := st.AradCharOverrides[uint32(ch.ID)]; ok {
			if clampedOvLv := aradClampLevel(ov.Level); ov.Level > 0 && clampedOvLv > lv {
				lv = clampedOvLv
			}
			exp = ov.Exp
			power += ov.BonusPower
			promoteTier = aradNormalizeRewardedLevel(ov.PromoteTier)
		}
		lv, exp = aradNormalizeLevelExp(aradAdvGradeAdventure, lv, exp)
		out = append(out, protocol.AradMercRecord{
			ServerFlag:  serverID,
			CharID:      uint32(ch.ID),
			MercUID:     0,
			Name:        ch.Name,
			Grade:       aradAdvGradeAdventure,
			Job:         int8(ch.Profession),
			GrowType:    grow,
			Level:       lv,
			Exp:         exp,
			CombatPower: power,
			PromoteTier: promoteTier,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CharID < out[j].CharID
	})
	return out
}

func buildAradAdventureSummonInfoPayload(st persistedAdventureClub) []byte {
	return protocol.EncodeAradAdventureSummonInfo(
		st.AradGrowCapsules,
		st.AradWeeklyGoldSummonCount,
		st.AradTutorialDone,
		st.AradFirstFreeSummonUsed,
		true,
	)
}

const aradAdventureRegionStageCount uint32 = 50

// aradAdventureOpenRegions computes the highest unlocked Normal and Hard region
// IDs stored at CAradAdventureManager+0x8a8 / +0x8ac via NOTI 1881 (0x140fa0690).
// World Select (0x140fa1f40) checks worldDef->regionIDs[0] <= openRegionID:
//   - World 1 (Grand Flores, grandflores.wld): regions 1..4 -> regionIDs[0] == 1
//   - World 2 (Snow Mountain, icewall.wld):    regions 5..8 -> regionIDs[0] == 5
func aradAdventureOpenRegions(st persistedAdventureClub) (normalOpen, hardOpen uint32) {
	normalOpen = 1
	for r := uint32(1); r <= 7; r++ {
		if st.AradNormalClearStages[r-1] < aradAdventureRegionStageCount {
			break
		}
		normalOpen = r + 1
	}

	world1NormalCleared := true
	for i := 0; i < 4; i++ {
		if st.AradNormalClearStages[i] < aradAdventureRegionStageCount {
			world1NormalCleared = false
			break
		}
	}
	if !world1NormalCleared {
		return normalOpen, 0
	}
	hardOpen = 1
	for r := uint32(1); r <= 3; r++ {
		if st.AradHardClearStages[r-1] < aradAdventureRegionStageCount {
			return normalOpen, hardOpen
		}
		hardOpen = r + 1
	}

	world2NormalCleared := true
	for i := 4; i < 8; i++ {
		if st.AradNormalClearStages[i] < aradAdventureRegionStageCount {
			world2NormalCleared = false
			break
		}
	}
	if world2NormalCleared && st.AradHardClearStages[3] >= aradAdventureRegionStageCount {
		hardOpen = 5
		for r := uint32(5); r <= 7; r++ {
			if st.AradHardClearStages[r-1] < aradAdventureRegionStageCount {
				break
			}
			hardOpen = r + 1
		}
	}
	return normalOpen, hardOpen
}

func buildAradAdventureRegionsPayload(st persistedAdventureClub) []byte {
	regions := make([]protocol.AradAdventureRegionState, 0, 8)
	for r := uint32(1); r <= 8; r++ {
		regions = append(regions, protocol.AradAdventureRegionState{
			RegionID:         r,
			NormalClearStage: st.AradNormalClearStages[r-1],
			HardClearStage:   st.AradHardClearStages[r-1],
			Traits: [3]byte{
				byte(1 + (r-1)%14),
				byte(15 + (r-1)%5),
				byte(20 + (r-1)%4),
			},
		})
	}
	limitRegion := st.AradLimitRegionID
	if limitRegion == 0 || limitRegion > 8 {
		limitRegion = 1
	}
	normalOpen, hardOpen := aradAdventureOpenRegions(st)
	return protocol.EncodeAradAdventureRegions(limitRegion, st.AradLimitDailyCleared, normalOpen, hardOpen, regions)
}

func rollAradMercGrade(nextRand func(uint32) uint32) uint32 {
	var total uint32
	for _, w := range aradMercGradeRates {
		total += w
	}
	r := nextRand(total)
	var acc uint32
	for grade, w := range aradMercGradeRates {
		acc += w
		if r < acc {
			return uint32(grade)
		}
	}
	return 0
}

func consumeBagItemsByPriority(bag *inventory.Bag, templateIDs []uint32, need uint32) ([]uint16, bool) {
	if need == 0 {
		return nil, true
	}
	if bag == nil {
		return nil, false
	}
	var total uint64
	for _, tpl := range templateIDs {
		total += uint64(bagTemplateTotal(*bag, tpl))
	}
	if total < uint64(need) {
		return nil, false
	}
	rem := need
	var emptied []uint16
	for _, tpl := range templateIDs {
		if rem == 0 {
			break
		}
		if bag.Space2A != nil {
			if cur := bag.Space2A[tpl]; cur > 0 {
				take := cur
				if take > rem {
					take = rem
				}
				if take == cur {
					delete(bag.Space2A, tpl)
				} else {
					bag.Space2A[tpl] = cur - take
				}
				rem -= take
			}
		}
		for i := 0; i < len(bag.Items) && rem > 0; {
			if bag.Items[i].Template != tpl || bag.Items[i].Amount == 0 {
				i++
				continue
			}
			take := bag.Items[i].Amount
			if take > rem {
				take = rem
			}
			bag.Items[i].Amount -= take
			rem -= take
			if bag.Items[i].Amount == 0 {
				emptied = append(emptied, bag.Items[i].Slot)
				bag.Items = append(bag.Items[:i], bag.Items[i+1:]...)
				continue
			}
			i++
		}
	}
	return emptied, rem == 0
}

func specialShopRemainingCount(st persistedAdventureClub) bool {
	for _, it := range adventureSpecialShopCatalog {
		bought := uint32(0)
		if st.SpecialShopPurchases != nil {
			bought = st.SpecialShopPurchases[it.ItemTemplate]
		}
		if bought < it.MaxBuy {
			return true
		}
	}
	return false
}

func buildSpecialShopPayload(st persistedAdventureClub) []byte {
	items := make([]protocol.AdventureSpecialShopItem, 0, len(adventureSpecialShopCatalog))
	var usedCount uint32
	for _, it := range adventureSpecialShopCatalog {
		bought := uint32(0)
		if st.SpecialShopPurchases != nil {
			bought = st.SpecialShopPurchases[it.ItemTemplate]
		}
		usedCount += bought
		items = append(items, protocol.AdventureSpecialShopItem{
			ItemTemplate: it.ItemTemplate,
			BoughtCount:  bought,
			Cost:         it.Cost,
		})
	}
	enabled := !st.SpecialShopDismissed && len(items) > 0 && specialShopRemainingCount(st)
	return protocol.AdventureSpecialShopState(enabled, usedCount, items)
}

func grantAdventureCoins(st *persistedAdventureClub, delta uint32) (oldCoins, newCoins uint32) {
	if st == nil || delta == 0 {
		return 0, 0
	}
	oldCoins = st.AdventureCoins
	if st.AdventureCoins < adventureCoinMaxPoints {
		next := st.AdventureCoins + delta
		if next > adventureCoinMaxPoints {
			next = adventureCoinMaxPoints
		}
		st.AdventureCoins = next
	}
	return oldCoins, st.AdventureCoins
}

func loadAdventureClub(ctx context.Context, store *storage.Store, account int64, now time.Time) (persistedAdventureClub, []protocol.AdventureCollectionEntry, error) {
	var st persistedAdventureClub
	if store == nil {
		st.ClubLevel = 1
		st.ConsecutiveLoginDays = 1
		st.WeeklyDungeonCols = defaultWeeklyDungeonCols
		st.MonthKey = adventureMonthKey(now)
		st.WeekKey = adventureWeekKey(now)
		st.AradTabs = defaultAradAdventureTabs()
		return st, nil, nil
	}
	collection, chars := buildAdventureCollection(ctx, store, account)
	key := adventureClubKey(account)
	ok, err := store.Database().Get(adventureClubTable, key, &st)
	if err != nil {
		return st, collection, err
	}
	if len(st.ClubNameRaw) > 0 {
		st.ClubName = string(st.ClubNameRaw)
	}
	dirty := false
	if !ok || !st.Initialized {
		lvl, exp, crystals := seedAdventureClubFromChars(chars)
		st.Initialized = true
		st.ClubLevel = lvl
		st.ClubExp = exp
		st.HonorCrystals = crystals
		st.WeeklyDungeonCols = defaultWeeklyDungeonCols
		st.MonthKey = adventureMonthKey(now)
		st.WeekKey = adventureWeekKey(now)
		st.AradTabs = defaultAradAdventureTabs()
		st.Markers = buildDefaultWeeklyMarkers(st.WeeklyDungeonCols)
		dirty = true
	}
	if st.ClubLevel == 0 {
		st.ClubLevel = 1
		dirty = true
	}
	if floorLv, floorExp, _ := seedAdventureClubFromChars(chars); adventureClubLevelExpLess(st.ClubLevel, st.ClubExp, floorLv, floorExp) {
		st.ClubLevel = floorLv
		st.ClubExp = floorExp
		dirty = true
	}
	if st.WeeklyDungeonCols == ([5]byte{}) {
		st.WeeklyDungeonCols = defaultWeeklyDungeonCols
		dirty = true
	}
	if st.Markers[0][0] == 0 && st.WeeklyDungeonCols[0] != 0 {
		st.Markers = buildDefaultWeeklyMarkers(st.WeeklyDungeonCols)
		dirty = true
	}
	if len(st.SquadCharIDs) > 0 {
		prevLen := len(st.SquadCharSlots)
		resolveSquadCharSlots(&st, chars)
		if len(st.SquadCharSlots) != prevLen {
			dirty = true
		}
	}
	if ensureAradAdventureTabs(&st) {
		dirty = true
	}
	if advanceAradAdventureTimers(&st, now) {
		dirty = true
	}
	if len(st.AradCharOverrides) > 0 && len(chars) > 0 {
		for _, ch := range chars {
			cid := uint32(ch.ID)
			ov, exists := st.AradCharOverrides[cid]
			if !exists {
				continue
			}
			var cs character.State
			_ = json.Unmarshal(ch.State, &cs)
			baseLv := aradClampLevel(uint32(cs.Level))
			normLv := ov.Level
			if normLv < baseLv {
				normLv = baseLv
			}
			newLv, newExp := aradNormalizeLevelExp(aradAdvGradeAdventure, normLv, ov.Exp)
			if newLv != ov.Level || newExp != ov.Exp {
				ov.Level = newLv
				ov.Exp = newExp
				st.AradCharOverrides[cid] = ov
				dirty = true
			}
		}
	}
	if updateConsecutiveLogin(&st, now) {
		dirty = true
	}
	if !st.AradTutorialDone && (st.AradFirstFreeSummonUsed || len(st.AradMercs) > 0 || st.AradTotalRuns > 0) {
		st.AradTutorialDone = true
		dirty = true
	}
	curDay := adventureDayKey(now)
	if st.AradDayKey != curDay {
		st.AradDayKey = curDay
		st.AradLimitDailyCleared = 0
		if st.AradLimitRegionID == 0 || st.AradLimitRegionID >= 8 {
			st.AradLimitRegionID = 1
		} else {
			st.AradLimitRegionID++
		}
		dirty = true
	}
	curMonth := adventureMonthKey(now)
	if st.MonthKey != curMonth {
		st.MonthKey = curMonth
		st.Purchases = nil
		st.SpecialShopPurchases = nil
		st.SpecialShopDismissed = false
		st.AdventureCoins = 0
		st.AdventureCoinExp = 0
		dirty = true
	}
	curWeek := adventureWeekKey(now)
	if st.WeekKey != curWeek {
		st.WeekKey = curWeek
		st.WeeklyClears = nil
		st.WeeklyClearsByChar = nil
		st.GrowthCapsuleClaimed = 0
		st.AradWeeklyGoldSummonCount = 0
		st.AradSubjugWeeklyUsed = nil
		for t := 0; t < 2; t++ {
			for s := 0; s < protocol.AradAdventureSlotsPerTab; s++ {
				if st.AradTabs[t].Slots[s].AreaID != 0 {
					st.AradTabs[t].Slots[s].ClearCount = 0
					st.AradTabs[t].Slots[s].ClearStatus = 0
				}
			}
		}
		st.AradActiveConquerTab = activeConquerTab(st)
		dirty = true
	}
	if dirty {
		if err := saveAdventureClub(store, account, st); err != nil {
			return st, collection, err
		}
	}
	return st, collection, nil
}

func saveAdventureClub(store *storage.Store, account int64, st persistedAdventureClub) error {
	if store == nil {
		return nil
	}
	return store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put(adventureClubTable, adventureClubKey(account), st)
	})
}

func buildAdventureOverviewPayload(store *storage.Store, account int64, actorID uint16, serverID byte, st persistedAdventureClub, collection []protocol.AdventureCollectionEntry, now time.Time) protocol.AdventureOverview {
	purchases := make([]protocol.AdventureShopPurchase, 0, len(st.Purchases))
	for tpl, cnt := range st.Purchases {
		if tpl == 0 || cnt == 0 {
			continue
		}
		purchases = append(purchases, protocol.AdventureShopPurchase{
			ItemTemplate: tpl,
			BoughtCount:  cnt,
		})
	}
	sort.Slice(purchases, func(i, j int) bool {
		return purchases[i].ItemTemplate < purchases[j].ItemTemplate
	})

	var shops [protocol.AdventureShopSlotCount]protocol.AdventureShopBalance
	shops[adventureHonorCrystalShopIdx] = protocol.AdventureShopBalance{
		Points: st.HonorCrystals,
		Exp:    st.HonorCrystalExp,
	}
	shops[adventureCoinShopIdx] = protocol.AdventureShopBalance{
		Points: st.AdventureCoins,
		Exp:    st.AdventureCoinExp,
	}

	var markerClears [protocol.AdventureMarkerMaxSlots]uint32
	for i := 0; i < protocol.AdventureMarkerMaxSlots; i++ {
		if st.WeeklyClears != nil {
			markerClears[i] = st.WeeklyClears[st.Markers[i][0]]
		}
	}

	loginDays := st.ConsecutiveLoginDays
	if loginDays == 0 {
		loginDays = 1
	}

	return protocol.AdventureOverview{
		ActorID:              actorID,
		CreatedDate:          accountCreatedDateYYYYMMDD(store, account, now),
		ClubName:             st.ClubName,
		ClubLevel:            st.ClubLevel,
		ClubExp:              st.ClubExp,
		ConsecutiveLoginDays: loginDays,
		ContentMastery:       st.ContentMastery,
		Collection:           adventureRepresentatives(store, account, collection),
		CollectionServer:     serverID,
		Shops:                shops,
		Purchases:            purchases,
		Markers:              st.Markers,
		MarkerClears:         markerClears,
		GrowthCapsuleExp:     st.GrowthCapsuleExp,
		GrowthCapsuleClaimed: st.GrowthCapsuleClaimed,
		HonorRankID:          computeHonorRankID(st.ContentMastery),
	}
}

// adventurePacketsOnEntry emits initial restore packets for ALL Explorer Club tabs:
//   - NOTI 1331: Basic Info, Traits, Collection, Shop balances/limits, Weekly clears
//   - NOTI 1884: Adventure Special Shop state
//   - NOTI 2175: Achievements, Challenges, Stage, and Main Challenge
//   - NOTI 1969 + NOTI 1970: Arad Adventure board, expeditions/subjugation, and mercs
//   - NOTI 1888 + NOTI 1889: Elite Characters / Squad slots
func adventurePacketsOnEntry(store *storage.Store, account int64, actorID uint16, now time.Time) []outboundPacket {
	return adventurePacketsOnEntryWithContext(store, account, actorID, 1, nil, now)
}

func adventurePacketsOnEntryWithContext(store *storage.Store, account int64, actorID uint16, serverID byte, eq *inventory.EquipmentCatalog, now time.Time) []outboundPacket {
	if store == nil {
		return nil
	}
	if serverID == 0 {
		serverID = 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st, collection, err := loadAdventureClub(ctx, store, account, now)
	if err != nil {
		return nil
	}
	overview := buildAdventureOverviewPayload(store, account, actorID, serverID, st, collection, now)
	overview.Achievements = explorerAchievementSnapshot(ctx, store, account, eq, st.MainChallengeID)
	return []outboundPacket{
		{
			Name:    "adventure_overview_restored",
			Kind:    0,
			ID:      protocol.NotiAdventureOverview,
			Payload: protocol.AdventureOverviewBody(overview),
		},
		{
			Name:    "adventure_special_shop_restored",
			Kind:    0,
			ID:      protocol.NotiAdventureSpecialShop,
			Payload: buildSpecialShopPayload(st),
		},
		{
			Name:    "adventure_achievements_restored",
			Kind:    0,
			ID:      protocol.NotiAdventureAchievements,
			Payload: protocol.EncodeAdventureAchievements(overview.Achievements),
		},
		{
			Name:    "arad_adventure_board_restored",
			Kind:    0,
			ID:      protocol.NotiAradAdventureBoard,
			Payload: protocol.EncodeAradAdventureBoard(activeConquerTab(st), st.AradTabs),
		},
		{
			Name:    "arad_adventure_mercs_restored",
			Kind:    0,
			ID:      protocol.NotiAradAdventureMercs,
			Payload: protocol.EncodeAradAdventureMercs(buildAradAdventureMercEntries(st, collection)),
		},
		{
			Name:    "arad_adventure_regions_restored",
			Kind:    0,
			ID:      protocol.NotiAradAdventureRegions,
			Payload: buildAradAdventureRegionsPayload(st),
		},
		{
			Name:    "arad_adventure_merc_list_restored",
			Kind:    0,
			ID:      protocol.NotiAradAdventureMercList,
			Payload: protocol.EncodeAradAdventureMercList(0, buildAradAdventureMercListRecords(st)),
		},
		{
			Name:    "arad_adventure_summon_info_restored",
			Kind:    0,
			ID:      protocol.NotiAradAdventureSummonInfo,
			Payload: buildAradAdventureSummonInfoPayload(st),
		},
		{
			Name:    "arad_adventure_abilities_restored",
			Kind:    0,
			ID:      protocol.NotiAradAdventureAbilities,
			Payload: buildAradAdventureAbilitiesPayload(st),
		},
		{
			Name:    "arad_adventure_presets_restored",
			Kind:    0,
			ID:      protocol.NotiAradAdventurePresets,
			Payload: buildAradAdventurePresetsPayload(st),
		},
		{
			Name:    "arad_adventure_char_list_restored",
			Kind:    0,
			ID:      protocol.NotiAradAdventureCharList,
			Payload: protocol.EncodeAradAdventureMercList(0, buildAradAdventureCharListRecords(ctx, store, account, serverID, eq, st)),
		},
		{
			Name:    "adventure_squad_clear",
			Kind:    0,
			ID:      protocol.NotiSquadClear,
			Payload: nil,
		},
		{
			Name:    "adventure_squad_restored",
			Kind:    0,
			ID:      protocol.NotiSquadSync,
			Payload: protocol.SquadSyncPayload(st.SquadCharSlots, st.SquadAPCSlots),
		},
	}
}

func (w *worldSession) characterSelectAdventurePackets(now time.Time) []outboundPacket {
	if w == nil || w.characters == nil || w.characters.Store == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st, collection, err := loadAdventureClub(ctx, w.characters.Store, w.account, now)
	if err != nil {
		return nil
	}
	overview := buildAdventureOverviewPayload(w.characters.Store, w.account, 0, aradAdventureServerID(w), st, collection, now)
	renameFlag := byte(0)
	if st.ClubName == "" {
		renameFlag = 1
	}
	return []outboundPacket{
		{
			Name:    "adventure_select_overview_restored",
			Kind:    0,
			ID:      protocol.NotiAdventureOverview,
			Payload: protocol.AdventureOverviewBody(overview),
		},
		{
			Name:    "adventure_club_name_init",
			Kind:    0,
			ID:      protocol.NotiAdventureClubName,
			Payload: protocol.AdventureClubNameInit(st.ClubName, renameFlag),
		},
	}
}

func adventureCommandEventKey(prefix string, rawFrame []byte, fallback string) string {
	if len(rawFrame) > 0 {
		sum := sha256.Sum256(rawFrame)
		return fmt.Sprintf("%s:raw:%x", prefix, sum)
	}
	return fmt.Sprintf("%s:%s", prefix, fallback)
}

func aradAdventureRewardClaimOnce(ctx context.Context, store *storage.Store, role storage.Character, cmdID uint16, rawFrame []byte) bool {
	if len(rawFrame) == 0 || store == nil || role.ID == 0 {
		return true
	}
	eventKey := adventureCommandEventKey(fmt.Sprintf("arad_adventure_claim_%d", cmdID), rawFrame, "")
	_, applied, err := store.CommitCharacterEvent(ctx, role.AccountID, role.ID, role.ConfigVersion, eventKey, "arad_adventure_claim", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		return current.State, json.RawMessage(`{}`), nil
	})
	if err != nil {
		return false
	}
	return applied
}

func (w *worldSession) deliverAdventureShopItem(ctx context.Context, template, amount uint32, rawFrame []byte, now time.Time) ([]outboundPacket, bool, error) {
	if w == nil || w.characters == nil || w.loot == nil || w.role.ID == 0 {
		return nil, false, fmt.Errorf("missing character or loot service")
	}
	if inventory.IsAradAdventureSpace2ATemplate(template) {
		if amount == 0 {
			return nil, false, fmt.Errorf("invalid adventure shop quantity")
		}
		if migrated, _, merr := w.characters.Store.MigrateCharacterSpace2A(ctx, w.account, w.role.ID, extractLegacySpace2A); merr == nil && migrated.ID != 0 {
			migrated.WireID = w.role.WireID
			w.role = migrated
		}
		eventKey := adventureCommandEventKey("adventure_shop_buy", rawFrame, fmt.Sprintf("%d:%d:%d", template, amount, now.UnixNano()))
		saved, applied, err := w.characters.Store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, eventKey, "adventure_shop_buy", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
			return current.State, json.RawMessage(`{}`), nil
		})
		if err != nil {
			return nil, false, err
		}
		if !applied {
			return nil, false, nil
		}
		saved.WireID = w.role.WireID
		w.role = saved
		acctSpace2A, uerr := w.characters.Store.UpdateAccountSpace2A(w.account, map[uint32]int64{template: int64(amount)})
		if uerr != nil {
			return nil, false, uerr
		}
		var out []outboundPacket
		if bag, berr := inventory.ReadBag(w.role.State); berr == nil {
			if djUpd, djErr := aradAdventureSpace2AUpdatePayloadWithAccount(bag, acctSpace2A); djErr == nil {
				out = append(out, outboundPacket{"adventure_shop_space2a", 0, 14, djUpd})
			}
		}
		return out, true, nil
	}
	eventKey := adventureCommandEventKey("adventure_shop_buy", rawFrame, fmt.Sprintf("%d:%d:%d", template, amount, now.UnixNano()))
	var (
		saved     storage.Character
		finalMats map[uint32]uint32
		applied   bool
		err       error
	)
	if inventory.IsAccountCubeOrSoul(template) {
		saved, finalMats, applied, err = w.characters.Store.CommitCharacterEventWithMaterialDeltas(ctx, w.account, w.role.ID, w.role.ConfigVersion, eventKey, "adventure_shop_buy", func(current storage.Character, _ map[uint32]uint32) (json.RawMessage, json.RawMessage, map[uint32]int64, error) {
			if amount == 0 {
				return nil, nil, nil, fmt.Errorf("invalid adventure shop quantity")
			}
			receipt, rerr := json.Marshal(map[string]any{"template": template, "amount": amount})
			if rerr != nil {
				return nil, nil, nil, rerr
			}
			return current.State, receipt, map[uint32]int64{template: int64(amount)}, nil
		})
	} else {
		saved, applied, err = w.characters.Store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, eventKey, "adventure_shop_buy", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
			bag, err := inventory.ReadBag(current.State)
			if err != nil {
				return nil, nil, err
			}
			switch {
			case inventory.IsAvatarTemplate(template):
				ids := make([]uint32, amount)
				for i := range ids {
					ids[i] = template
				}
				bag, _, err = bag.AddAvatars(ids)
			case inventory.IsCreatureTemplate(template):
				ids := make([]uint32, amount)
				for i := range ids {
					ids[i] = template
				}
				bag, _, err = bag.AddCreatures(ids)
			case inventory.IsCreatureArtifactTemplate(template):
				ids := make([]uint32, amount)
				for i := range ids {
					ids[i] = template
				}
				bag, _, err = bag.AddCreatureArtifacts(ids)
			case inventory.IsCreatureStackableTemplate(template):
				bag, _, err = bag.AddCreatureItems(template, amount)
			case inventory.IsInsigniaTemplate(template):
				ids := make([]uint32, amount)
				for i := range ids {
					ids[i] = template
				}
				bag, _, err = bag.AddInsignias(ids)
			case inventory.IsFlagGemTemplate(template):
				bag, _, err = bag.AddGems(template, amount)
			case inventory.IsTalismanTemplate(template):
				ids := make([]uint32, amount)
				for i := range ids {
					ids[i] = template
				}
				bag, _, err = bag.AddTalismans(ids)
			case inventory.IsRuneTemplate(template):
				bag, _, err = bag.AddRunes(template, amount)
			case inventory.IsKnownOrdinaryEquipment(template):
				bag, _, err = bag.AddRawEquipment(w.loot.BagRules.EquipmentSlots, template, inventory.OrdinaryEquipmentDurability(template), amount)
			default:
				local := catalog.LootCatalog{
					Source: w.loot.Catalog.Source,
					Items: map[uint32]catalog.LootItem{
						template: localCatalogEntry(w.loot.Catalog, template, amount),
					},
				}
				bag, _, err = bag.Add(local, w.loot.BagRules, template, amount)
			}
			if err != nil {
				return nil, nil, err
			}
			nextState, err := inventory.SaveBag(current.State, bag)
			if err != nil {
				return nil, nil, err
			}
			receipt, err := json.Marshal(map[string]any{"template": template, "amount": amount})
			return nextState, receipt, err
		})
	}
	if err != nil {
		return nil, false, err
	}
	saved.WireID = w.role.WireID
	w.role = saved

	var out []outboundPacket
	if bag, err := inventory.ReadBag(saved.State); err == nil {
		rows := bag.Rows()
		if len(finalMats) > 0 {
			rows = inventory.MergeAccountCubeSoulRows(rows, finalMats)
		}
		if upd, err := protocol.US224InventoryUpdate(rows); err == nil {
			out = append(out, outboundPacket{"adventure_shop_inventory", 0, 14, upd})
		}
		if isAccountEventSpace2AItem(template) {
			if djUpd, djErr := aradAdventureSpace2AUpdatePayloadWithAccount(bag, w.accountSpace2A()); djErr == nil {
				out = append(out, outboundPacket{"adventure_shop_space2a", 0, 14, djUpd})
			}
		}
		restoredSpace := false
		if inventory.IsAvatarTemplate(template) {
			if avInv, err := protocol.US224AvatarRestoreWithEmblems(bag.AvatarCapacity(), bag.AvatarRows(), bag.AvatarEmblemMap()); err == nil {
				out = append(out, outboundPacket{"adventure_shop_avatars", 0, 13, avInv})
				restoredSpace = true
			}
		}
		if inventory.IsCreatureTemplate(template) || inventory.IsCreatureArtifactTemplate(template) || inventory.IsCreatureStackableTemplate(template) {
			if entries := bag.CreatureInfoEntries(); len(entries) > 0 {
				out = append(out, outboundPacket{"adventure_shop_creature_info", 0, protocol.NotiCreatureInfo, protocol.CreatureInfoList(entries)})
			}
			if crInv, err := protocol.US224CreatureRestore(bag.CreatureRows()); err == nil {
				out = append(out, outboundPacket{"adventure_shop_creatures", 0, 13, crInv})
				restoredSpace = true
			}
		}
		if inventory.IsInsigniaTemplate(template) || inventory.IsFlagGemTemplate(template) {
			if insInv, err := protocol.US224InsigniaRestore(bag.InsigniaRows()); err == nil {
				out = append(out, outboundPacket{"adventure_shop_insignias", 0, 13, insInv})
				restoredSpace = true
			}
		}
		if inventory.IsTalismanTemplate(template) || inventory.IsRuneTemplate(template) {
			if talInv, err := protocol.US224TalismanRestore(bag.TalismanRows()); err == nil {
				out = append(out, outboundPacket{"adventure_shop_talismans", 0, 13, talInv})
				restoredSpace = true
			}
		}
		if restoredSpace {
			locks := bag.LockedItemEntries(now.Unix())
			if w.vaults != nil {
				locks = append(locks, w.vaults.LockedItemEntries(ctx, saved, now.Unix())...)
			}
			if len(locks) > 0 {
				if lockBody, lockErr := protocol.ItemLockListNoti(locks); lockErr == nil {
					out = append(out, outboundPacket{"adventure_shop_locks", 0, protocol.NotiItemLockList, lockBody})
				}
			}
		}
	}
	return out, applied, nil
}

func (w *worldSession) deliverAdventureSubjugRewards(ctx context.Context, rewards [][2]uint32, rawFrame []byte, now time.Time) ([]outboundPacket, bool, error) {
	if w == nil || w.characters == nil || w.loot == nil || w.role.ID == 0 || len(rewards) == 0 {
		return nil, false, fmt.Errorf("missing character, loot service, or subjugation rewards")
	}
	var (
		bagRewards    [][2]uint32
		space2ADeltas = map[uint32]int64{}
	)
	for _, rw := range rewards {
		tpl, amt := rw[0], rw[1]
		if tpl == 0 || amt == 0 {
			continue
		}
		if inventory.IsAradAdventureSpace2ATemplate(tpl) {
			space2ADeltas[tpl] += int64(amt)
		} else {
			bagRewards = append(bagRewards, rw)
		}
	}
	var (
		out     []outboundPacket
		applied = len(space2ADeltas) > 0
	)
	if len(bagRewards) > 0 {
		eventKey := adventureCommandEventKey("arad_subjug_claim_rewards", rawFrame, fmt.Sprintf("%d:%d", len(bagRewards), now.UnixNano()))
		saved, bagApplied, err := w.characters.Store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, eventKey, "arad_subjug_claim_rewards", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
			bag, err := inventory.ReadBag(current.State)
			if err != nil {
				return nil, nil, err
			}
			for _, rw := range bagRewards {
				tpl, amt := rw[0], rw[1]
				local := catalog.LootCatalog{
					Source: w.loot.Catalog.Source,
					Items: map[uint32]catalog.LootItem{
						tpl: localCatalogEntry(w.loot.Catalog, tpl, amt),
					},
				}
				bag, _, err = bag.Add(local, w.loot.BagRules, tpl, amt)
				if err != nil {
					return nil, nil, err
				}
			}
			nextState, err := inventory.SaveBag(current.State, bag)
			if err != nil {
				return nil, nil, err
			}
			receipt, err := json.Marshal(map[string]any{"rewards": bagRewards})
			return nextState, receipt, err
		})
		if err != nil {
			return nil, false, err
		}
		saved.WireID = w.role.WireID
		w.role = saved
		applied = applied || bagApplied
		if bag, err := inventory.ReadBag(saved.State); err == nil {
			if upd, err := protocol.US224InventoryUpdate(bag.Rows()); err == nil {
				out = append(out, outboundPacket{"adventure_subjug_inventory", 0, 14, upd})
			}
		}
	}
	if len(space2ADeltas) > 0 {
		if migrated, _, merr := w.characters.Store.MigrateCharacterSpace2A(ctx, w.account, w.role.ID, extractLegacySpace2A); merr == nil && migrated.ID != 0 {
			migrated.WireID = w.role.WireID
			w.role = migrated
		}
		acctSpace2A, uerr := w.characters.Store.UpdateAccountSpace2A(w.account, space2ADeltas)
		if uerr != nil {
			return nil, false, uerr
		}
		if bag, err := inventory.ReadBag(w.role.State); err == nil {
			if djUpd, djErr := aradAdventureSpace2AUpdatePayloadWithAccount(bag, acctSpace2A); djErr == nil {
				out = append(out, outboundPacket{"adventure_subjug_space2a", 0, 14, djUpd})
			}
		}
	}
	return out, applied, nil
}

func adventureRefusal(code uint16) []byte {
	return []byte{0, byte(code), byte(code >> 8)}
}

func (w *worldSession) deductAradSummonCost(ctx context.Context, rawFrame []byte, now time.Time, goldCost uint32, itemGroups [][]uint32, itemNeed uint32) ([]outboundPacket, bool, uint16, error) {
	if w == nil || w.characters == nil || w.role.ID == 0 {
		return nil, false, protocol.AradMercSummonErrGeneric, fmt.Errorf("missing character")
	}
	if goldCost == 0 && itemNeed == 0 {
		return nil, true, 0, nil
	}
	if itemNeed > 0 {
		if migrated, _, merr := w.characters.Store.MigrateCharacterSpace2A(ctx, w.account, w.role.ID, extractLegacySpace2A); merr == nil && migrated.ID != 0 {
			migrated.WireID = w.role.WireID
			w.role = migrated
		}
	}
	var acctSpace2A map[uint32]uint32
	if itemNeed > 0 {
		acctSpace2A, _ = w.characters.Store.AccountSpace2A(w.account)
		paidFromAcct := false
		for _, grp := range itemGroups {
			var avail uint64
			for _, tpl := range grp {
				avail += uint64(acctSpace2A[tpl])
			}
			if avail < uint64(itemNeed) {
				continue
			}
			// Record replay-safe event (and deduct gold if required) before mutating account Space 0x2a.
			eventKey := adventureCommandEventKey("arad_merc_summon_cost", rawFrame, fmt.Sprintf("%d:%d:%d", goldCost, itemNeed, now.UnixNano()))
			var insufficientGold bool
			saved, applied, gerr := w.characters.Store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, eventKey, "arad_merc_summon_cost", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
				if goldCost == 0 {
					return current.State, json.RawMessage(`{}`), nil
				}
				bag, err := inventory.ReadBag(current.State)
				if err != nil {
					return nil, nil, err
				}
				if bag.Gold < goldCost {
					insufficientGold = true
					return nil, nil, fmt.Errorf("insufficient gold: have %d need %d", bag.Gold, goldCost)
				}
				bag.Gold -= goldCost
				ns, err := inventory.SaveBag(current.State, bag)
				if err != nil {
					return nil, nil, err
				}
				return ns, json.RawMessage(`{}`), nil
			})
			if gerr != nil {
				if insufficientGold {
					return nil, false, protocol.AradMercSummonErrInsufficient, gerr
				}
				return nil, false, protocol.AradMercSummonErrGeneric, gerr
			}
			saved.WireID = w.role.WireID
			w.role = saved
			if !applied {
				return nil, false, 0, nil
			}
			rem := int64(itemNeed)
			deltas := map[uint32]int64{}
			for _, tpl := range grp {
				if rem <= 0 {
					break
				}
				have := int64(acctSpace2A[tpl])
				if have <= 0 {
					continue
				}
				take := min(have, rem)
				deltas[tpl] = -take
				rem -= take
			}
			updatedAcct, uerr := w.characters.Store.UpdateAccountSpace2A(w.account, deltas)
			if uerr != nil {
				return nil, false, protocol.AradMercSummonErrInsufficient, uerr
			}
			acctSpace2A = updatedAcct
			paidFromAcct = true
			break
		}
		if paidFromAcct {
			var out []outboundPacket
			if bag, err := inventory.ReadBag(w.role.State); err == nil {
				if upd, err := protocol.US224InventoryUpdate(bag.Rows()); err == nil {
					out = append(out, outboundPacket{Name: "arad_summon_inventory_sync", Kind: 0, ID: 14, Payload: upd})
				}
				if djUpd, djErr := aradAdventureSpace2AUpdatePayloadWithAccount(bag, acctSpace2A); djErr == nil {
					out = append(out, outboundPacket{Name: "arad_summon_space2a_sync", Kind: 0, ID: 14, Payload: djUpd})
				}
			}
			return out, true, 0, nil
		}
	}
	eventKey := adventureCommandEventKey("arad_merc_summon_cost", rawFrame, fmt.Sprintf("%d:%d:%d", goldCost, itemNeed, now.UnixNano()))
	var (
		emptied      []uint16
		usedSpace2A  bool
		insufficient bool
	)
	saved, applied, err := w.characters.Store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, eventKey, "arad_merc_summon_cost", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		bag, err := inventory.ReadBag(current.State)
		if err != nil {
			return nil, nil, err
		}
		if goldCost > 0 {
			if bag.Gold < goldCost {
				insufficient = true
				return nil, nil, fmt.Errorf("insufficient gold: have %d need %d", bag.Gold, goldCost)
			}
			bag.Gold -= goldCost
		}
		if itemNeed > 0 {
			paid := false
			for _, grp := range itemGroups {
				if slots, ok := consumeBagItemsByPriority(&bag, grp, itemNeed); ok {
					emptied = slots
					paid = true
					usedSpace2A = true
					break
				}
			}
			if !paid {
				insufficient = true
				return nil, nil, fmt.Errorf("insufficient summon tickets or rubies (need %d)", itemNeed)
			}
		}
		nextState, err := inventory.SaveBag(current.State, bag)
		if err != nil {
			return nil, nil, err
		}
		receipt, err := json.Marshal(map[string]any{"gold": goldCost, "item_need": itemNeed})
		return nextState, receipt, err
	})
	if err != nil {
		if insufficient {
			return nil, false, protocol.AradMercSummonErrInsufficient, err
		}
		return nil, false, protocol.AradMercSummonErrGeneric, err
	}
	saved.WireID = w.role.WireID
	w.role = saved

	var out []outboundPacket
	if bag, err := inventory.ReadBag(saved.State); err == nil {
		rows := append([][protocol.CurrentItemRecordSize]byte(nil), bag.Rows()...)
		if len(emptied) > 0 {
			occupied := make(map[uint16]bool, len(rows))
			for _, r := range rows {
				occupied[binary.LittleEndian.Uint16(r[0:2])] = true
			}
			for _, s := range emptied {
				if !occupied[s] {
					rows = append(rows, protocol.EmptySlotItem(s))
					occupied[s] = true
				}
			}
			sort.Slice(rows, func(i, j int) bool {
				return binary.LittleEndian.Uint16(rows[i][0:2]) < binary.LittleEndian.Uint16(rows[j][0:2])
			})
		}
		if upd, err := protocol.US224InventoryUpdate(rows); err == nil {
			out = append(out, outboundPacket{Name: "arad_summon_inventory_sync", Kind: 0, ID: 14, Payload: upd})
		}
		if usedSpace2A {
			if djUpd, djErr := aradAdventureSpace2AUpdatePayloadWithAccount(bag, w.accountSpace2A()); djErr == nil {
				out = append(out, outboundPacket{Name: "arad_summon_space2a_sync", Kind: 0, ID: 14, Payload: djUpd})
			}
		}
	}
	return out, applied, 0, nil
}

func (w *worldSession) handleAdventureCommand(ctx context.Context, cmdID uint16, plaintext []byte, now time.Time) ([]outboundPacket, map[string]any, error) {
	return w.handleAdventureCommandWithRaw(ctx, cmdID, nil, plaintext, now)
}

func (w *worldSession) handleAdventureCommandWithRaw(ctx context.Context, cmdID uint16, rawFrame, plaintext []byte, now time.Time) ([]outboundPacket, map[string]any, error) {
	if w == nil || w.characters == nil || (w.role.ID == 0 && !isSelectScreenAdventureCommand(cmdID)) {
		return nil, nil, fmt.Errorf("no active character")
	}
	if cmdID == protocol.CmdAdventureAchievementClaim {
		return w.handleExplorerAchievementClaim(ctx, plaintext)
	}
	if cmdID == protocol.CmdAradAdventureTutorial {
		if _, err := protocol.DecodeNewCharacterPassUIAction(plaintext); err == nil {
			// The on-wire Blitz adapter is not enabled. Intercept its exact
			// envelope before opening or mutating the unrelated Adventure row.
			return nil, map[string]any{"legacy_pass_disabled": true}, nil
		}
		if _, err := protocol.DecodeAradAdventureTutorialAction(plaintext); err != nil {
			return nil, nil, err
		}
	}
	store := w.characters.Store
	st, collection, err := loadAdventureClub(ctx, store, w.account, now)
	if err != nil {
		return nil, nil, err
	}

	switch cmdID {
	case protocol.CmdAdventureOverview:
		if len(plaintext) >= 2 {
			targetActor := binary.LittleEndian.Uint16(plaintext[0:2])
			if targetActor != 0 && targetActor != w.role.WireID {
				if target := w.worldHub().LookupByActor(targetActor); target != nil && target != w && target.characters != nil && target.characters.Store != nil {
					if tst, tcoll, terr := loadAdventureClub(ctx, target.characters.Store, target.account, now); terr == nil {
						overview := buildAdventureOverviewPayload(target.characters.Store, target.account, target.role.WireID, aradAdventureServerID(target), tst, tcoll, now)
						overview.Achievements = target.explorerAchievementSnapshot(ctx, tst.MainChallengeID)
						ack := protocol.AdventureOverviewAck(overview)
						return []outboundPacket{
								{Name: "adventure_overview_peer_ack", Kind: 1, ID: protocol.CmdAdventureOverview, Payload: ack},
								{Name: "adventure_achievements_other", Kind: 0, ID: protocol.NotiAdventureAchievementsOther, Payload: protocol.EncodeAdventureAchievements(overview.Achievements)},
							}, map[string]any{
								"target_actor": target.role.WireID,
								"club_name":    overview.ClubName,
								"club_level":   overview.ClubLevel,
								"bytes":        len(ack),
							}, nil
					}
				}
				if ai, ok := w.lookupTownAI(targetActor); ok && ai != nil {
					srvID := aradAdventureServerID(w)
					clubLv := townAIClubLevel(ai.Level)
					synthYear := uint32(2020 + (int(ai.ActorID) % 6))
					synthMonth := uint32(1 + (int(ai.ActorID) % 12))
					synthDay := uint32(1 + (int(ai.ActorID) % 28))
					overview := protocol.AdventureOverview{
						ActorID:              ai.ActorID,
						CreatedDate:          synthYear*10000 + synthMonth*100 + synthDay,
						ClubName:             protocol.SanitizeWireASCII(ai.Name+"Club", 16),
						ClubLevel:            clubLv,
						ClubExp:              uint64(clubLv) * 25000,
						ConsecutiveLoginDays: uint32(ai.Level)%20 + 1,
						CollectionServer:     srvID,
						Collection: []protocol.AdventureCollectionEntry{{
							Job:       int8(ai.Profession),
							GrowType:  int8(ai.Advancement),
							Level:     uint32(ai.Level),
							CharID:    uint32(ai.ActorID),
							Name:      ai.Name,
							Awakening: ai.Awakening,
						}},
						HonorRankID: 1,
					}
					ack := protocol.AdventureOverviewAck(overview)
					return []outboundPacket{
							{Name: "adventure_overview_ai_ack", Kind: 1, ID: protocol.CmdAdventureOverview, Payload: ack},
						}, map[string]any{
							"target_actor": ai.ActorID,
							"ai_name":      ai.Name,
							"club_name":    overview.ClubName,
							"club_level":   overview.ClubLevel,
							"bytes":        len(ack),
						}, nil
				}
			}
		}
		overview := buildAdventureOverviewPayload(store, w.account, w.role.WireID, aradAdventureServerID(w), st, collection, now)
		overview.Achievements = w.explorerAchievementSnapshot(ctx, st.MainChallengeID)
		ack := protocol.AdventureOverviewAck(overview)
		return []outboundPacket{
				{Name: "adventure_overview_ack", Kind: 1, ID: protocol.CmdAdventureOverview, Payload: ack},
				{Name: "adventure_special_shop_sync", Kind: 0, ID: protocol.NotiAdventureSpecialShop, Payload: buildSpecialShopPayload(st)},
				{Name: "adventure_achievements_sync", Kind: 0, ID: protocol.NotiAdventureAchievements, Payload: protocol.EncodeAdventureAchievements(overview.Achievements)},
			}, map[string]any{
				"club_level":     st.ClubLevel,
				"login_days":     st.ConsecutiveLoginDays,
				"honor_crystals": st.HonorCrystals,
				"coins":          st.AdventureCoins,
				"collection":     len(collection),
				"bytes":          len(ack),
			}, nil

	case protocol.CmdAdventureShopBuy:
		shopIdx, itemID, count, err := protocol.DecodeAdventureShopBuy(plaintext)
		if err != nil {
			return []outboundPacket{{Name: "adventure_shop_buy_refused", Kind: 1, ID: protocol.CmdAdventureShopBuy, Payload: adventureRefusal(3)}},
				map[string]any{"reason": err.Error()}, nil
		}
		if count == 0 {
			count = 1
		}
		shopItems, ok := adventureShopCatalog[shopIdx]
		if !ok {
			return []outboundPacket{{Name: "adventure_shop_buy_refused", Kind: 1, ID: protocol.CmdAdventureShopBuy, Payload: adventureRefusal(3)}},
				map[string]any{"reason": "unknown shop", "shop": shopIdx, "item": itemID}, nil
		}
		item, ok := shopItems[itemID]
		if !ok {
			return []outboundPacket{{Name: "adventure_shop_buy_refused", Kind: 1, ID: protocol.CmdAdventureShopBuy, Payload: adventureRefusal(3)}},
				map[string]any{"reason": "unknown shop item", "shop": shopIdx, "item": itemID}, nil
		}
		if st.ClubLevel < item.MinClubLevel {
			return []outboundPacket{{Name: "adventure_shop_buy_refused", Kind: 1, ID: protocol.CmdAdventureShopBuy, Payload: adventureRefusal(4)}},
				map[string]any{"reason": "club level too low", "have": st.ClubLevel, "need": item.MinClubLevel, "item": itemID}, nil
		}
		if st.Purchases == nil {
			st.Purchases = map[uint32]uint32{}
		}
		bought := st.Purchases[itemID]
		if uint64(bought)+uint64(count) > uint64(item.MaxBuy) {
			return []outboundPacket{{Name: "adventure_shop_buy_refused", Kind: 1, ID: protocol.CmdAdventureShopBuy, Payload: adventureRefusal(5)}},
				map[string]any{"reason": "monthly purchase limit reached", "bought": bought, "count": count, "max": item.MaxBuy, "item": itemID}, nil
		}
		totalCost := uint64(item.Cost) * uint64(count)
		switch shopIdx {
		case adventureHonorCrystalShopIdx:
			if uint64(st.HonorCrystals) < totalCost {
				return []outboundPacket{{Name: "adventure_shop_buy_refused", Kind: 1, ID: protocol.CmdAdventureShopBuy, Payload: adventureRefusal(6)}},
					map[string]any{"reason": "insufficient honor crystals", "have": st.HonorCrystals, "cost": totalCost}, nil
			}
		case adventureCoinShopIdx:
			if uint64(st.AdventureCoins) < totalCost {
				return []outboundPacket{{Name: "adventure_shop_buy_refused", Kind: 1, ID: protocol.CmdAdventureShopBuy, Payload: adventureRefusal(6)}},
					map[string]any{"reason": "insufficient adventure coins", "have": st.AdventureCoins, "cost": totalCost}, nil
			}
		}

		bagPackets, applied, err := w.deliverAdventureShopItem(ctx, itemID, count, rawFrame, now)
		if err != nil {
			return []outboundPacket{{Name: "adventure_shop_buy_refused", Kind: 1, ID: protocol.CmdAdventureShopBuy, Payload: adventureRefusal(7)}},
				map[string]any{"reason": err.Error(), "item": itemID}, nil
		}
		if applied {
			switch shopIdx {
			case adventureHonorCrystalShopIdx:
				st.HonorCrystals -= uint32(totalCost)
			case adventureCoinShopIdx:
				st.AdventureCoins -= uint32(totalCost)
			}
			st.Purchases[itemID] = bought + count
			if err := saveAdventureClub(store, w.account, st); err != nil {
				return nil, nil, err
			}
		}
		overview := buildAdventureOverviewPayload(store, w.account, w.role.WireID, aradAdventureServerID(w), st, collection, now)
		plan := make([]outboundPacket, 0, len(bagPackets)+2)
		plan = append(plan, bagPackets...)
		plan = append(plan,
			outboundPacket{Name: "adventure_overview_updated", Kind: 0, ID: protocol.NotiAdventureOverview, Payload: protocol.AdventureOverviewBody(overview)},
			outboundPacket{Name: "adventure_shop_buy_ack", Kind: 1, ID: protocol.CmdAdventureShopBuy, Payload: []byte{1}},
		)
		return plan, map[string]any{
			"shop":           shopIdx,
			"item":           itemID,
			"count":          count,
			"cost":           totalCost,
			"bought":         st.Purchases[itemID],
			"honor_crystals": st.HonorCrystals,
			"coins":          st.AdventureCoins,
		}, nil

	case protocol.CmdAdventureClubNameValidate:
		name, err := protocol.DecodeAdventureClubNameValidate(plaintext)
		if err != nil {
			return []outboundPacket{{Name: "adventure_club_name_validate_refused", Kind: 1, ID: protocol.CmdAdventureClubNameValidate, Payload: adventureRefusal(0x14)}},
				map[string]any{"reason": err.Error()}, nil
		}
		name = trimClubNameWire(name)
		if !isValidClubName(name) {
			return []outboundPacket{{Name: "adventure_club_name_validate_refused", Kind: 1, ID: protocol.CmdAdventureClubNameValidate, Payload: adventureRefusal(0x14)}},
				map[string]any{"reason": "invalid club name", "len": len(name)}, nil
		}
		if taken, terr := isClubNameTakenByOtherAccount(store, w.account, name); terr == nil && taken {
			return []outboundPacket{{Name: "adventure_club_name_validate_refused", Kind: 1, ID: protocol.CmdAdventureClubNameValidate, Payload: adventureRefusal(0x14)}},
				map[string]any{"reason": "club name already taken", "club_name": name}, nil
		}
		return []outboundPacket{
			{Name: "adventure_club_name_validate_ack", Kind: 1, ID: protocol.CmdAdventureClubNameValidate, Payload: protocol.AdventureClubNameValidateAck(name)},
		}, map[string]any{"club_name": name}, nil

	case protocol.CmdAdventureClubNameSet:
		name, err := protocol.DecodeAdventureClubNameSet(plaintext)
		if err != nil {
			return []outboundPacket{{Name: "adventure_club_name_refused", Kind: 1, ID: protocol.CmdAdventureClubNameSet, Payload: adventureRefusal(0x14)}},
				map[string]any{"reason": err.Error()}, nil
		}
		name = trimClubNameWire(name)
		if !isValidClubName(name) {
			return []outboundPacket{{Name: "adventure_club_name_refused", Kind: 1, ID: protocol.CmdAdventureClubNameSet, Payload: adventureRefusal(0x14)}},
				map[string]any{"reason": "invalid club name", "len": len(name)}, nil
		}
		if taken, terr := isClubNameTakenByOtherAccount(store, w.account, name); terr == nil && taken {
			return []outboundPacket{{Name: "adventure_club_name_refused", Kind: 1, ID: protocol.CmdAdventureClubNameSet, Payload: adventureRefusal(0x14)}},
				map[string]any{"reason": "club name already taken", "club_name": name}, nil
		}
		st.ClubName = name
		st.ClubNameRaw = append([]byte(nil), name...)
		if err := saveAdventureClub(store, w.account, st); err != nil {
			return nil, nil, err
		}
		overview := buildAdventureOverviewPayload(store, w.account, w.role.WireID, aradAdventureServerID(w), st, collection, now)
		return []outboundPacket{
			{Name: "adventure_overview_updated", Kind: 0, ID: protocol.NotiAdventureOverview, Payload: protocol.AdventureOverviewBody(overview)},
			{Name: "adventure_club_name_ack", Kind: 1, ID: protocol.CmdAdventureClubNameSet, Payload: protocol.AdventureClubNameAck(name)},
		}, map[string]any{"club_name": name}, nil

	case protocol.CmdAdventureClubNameCheck:
		name, err := protocol.DecodeAdventureClubNameCheck(plaintext)
		if err != nil {
			return []outboundPacket{{Name: "adventure_club_name_check_refused", Kind: 1, ID: protocol.CmdAdventureClubNameCheck, Payload: adventureRefusal(3)}},
				map[string]any{"reason": err.Error()}, nil
		}
		name = trimClubNameWire(name)
		if !isValidClubName(name) {
			return []outboundPacket{{Name: "adventure_club_name_check_refused", Kind: 1, ID: protocol.CmdAdventureClubNameCheck, Payload: adventureRefusal(3)}},
				map[string]any{"reason": "invalid club name", "len": len(name)}, nil
		}
		if taken, terr := isClubNameTakenByOtherAccount(store, w.account, name); terr == nil && taken {
			return []outboundPacket{{Name: "adventure_club_name_check_refused", Kind: 1, ID: protocol.CmdAdventureClubNameCheck, Payload: adventureRefusal(3)}},
				map[string]any{"reason": "club name already taken", "club_name": name}, nil
		}
		// Only initialize club name via 1431 when unset; do not clobber existing name.
		if st.ClubName == "" {
			st.ClubName = name
			st.ClubNameRaw = append([]byte(nil), name...)
			if err := saveAdventureClub(store, w.account, st); err != nil {
				return nil, nil, err
			}
		}
		overview := buildAdventureOverviewPayload(store, w.account, w.role.WireID, aradAdventureServerID(w), st, collection, now)
		return []outboundPacket{
			{Name: "adventure_overview_updated", Kind: 0, ID: protocol.NotiAdventureOverview, Payload: protocol.AdventureOverviewBody(overview)},
			{Name: "adventure_club_name_check_ack", Kind: 1, ID: protocol.CmdAdventureClubNameCheck, Payload: protocol.AdventureClubNameCheckAck(st.ClubName, 1)},
		}, map[string]any{"club_name": st.ClubName}, nil

	case protocol.CmdAdventureCollectionQuery, protocol.CmdAdventureCollectionUpdate, protocol.CmdAdventureCollectionClear:
		return w.handleAdventureCollection(ctx, cmdID, plaintext, st)

	case protocol.CmdAdventureCapsuleClaim:
		count, err := protocol.DecodeAdventureCapsuleClaim(plaintext)
		if err != nil {
			return []outboundPacket{{Name: "adventure_capsule_refused", Kind: 1, ID: protocol.CmdAdventureCapsuleClaim, Payload: adventureRefusal(3)}},
				map[string]any{"reason": err.Error()}, nil
		}
		if count == 0 {
			count = 1
		}
		if uint64(st.GrowthCapsuleClaimed)+uint64(count) > adventureCapsuleMaxCount {
			if uint64(st.GrowthCapsuleClaimed) >= adventureCapsuleMaxCount {
				return []outboundPacket{{Name: "adventure_capsule_refused", Kind: 1, ID: protocol.CmdAdventureCapsuleClaim, Payload: adventureRefusal(5)}},
					map[string]any{"reason": "weekly growth capsule limit reached", "claimed": st.GrowthCapsuleClaimed}, nil
			}
			count = byte(adventureCapsuleMaxCount - uint64(st.GrowthCapsuleClaimed))
		}
		if w.level < adventureCapsuleMinLevel || w.level >= adventureCapsuleMaxLevel {
			return []outboundPacket{{Name: "adventure_capsule_refused", Kind: 1, ID: protocol.CmdAdventureCapsuleClaim, Payload: adventureRefusal(4)}},
				map[string]any{"reason": "character level out of capsule range", "level": w.level}, nil
		}
		avail := st.GrowthCapsuleExp / adventureCapsuleExpPerUnit
		if uint64(count) > avail {
			return []outboundPacket{{Name: "adventure_capsule_refused", Kind: 1, ID: protocol.CmdAdventureCapsuleClaim, Payload: adventureRefusal(5)}},
				map[string]any{"reason": "insufficient growth capsules", "have": avail, "want": count}, nil
		}
		usedCaps := count
		gainExp := uint64(usedCaps) * adventureCapsuleGrantExp
		prevLevel := w.level
		var expNoti []byte
		capsuleApplied := w.progression == nil
		if w.progression != nil {
			eventKey := adventureCommandEventKey("adventure_capsule_claim", rawFrame, fmt.Sprintf("%d:%d", count, now.UnixNano()))
			saved, applied, err := store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, eventKey, "adventure_capsule_claim", func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
				var curState character.State
				if uerr := json.Unmarshal(current.State, &curState); uerr != nil {
					return nil, nil, uerr
				}
				if curState.Level < adventureCapsuleMinLevel || curState.Level >= adventureCapsuleMaxLevel {
					return nil, nil, fmt.Errorf("character level %d out of capsule range", curState.Level)
				}
				// Stop consuming capsules once the character reaches level cap (100).
				effective := byte(0)
				simChar := current
				var totalGain uint64
				for i := byte(0); i < count; i++ {
					nextChar, adv, aerr := w.progression.ApplyGain(simChar, adventureCapsuleGrantExp)
					if aerr != nil {
						return nil, nil, aerr
					}
					simChar = nextChar
					totalGain += adventureCapsuleGrantExp
					effective++
					if adv.Level >= adventureCapsuleMaxLevel {
						break
					}
				}
				if effective == 0 {
					return nil, nil, fmt.Errorf("character already at level cap")
				}
				usedCaps = effective
				gainExp = totalGain
				receipt, err := json.Marshal(map[string]any{"capsules": usedCaps, "gain": gainExp})
				return simChar.State, receipt, err
			})
			if err != nil {
				return []outboundPacket{{Name: "adventure_capsule_refused", Kind: 1, ID: protocol.CmdAdventureCapsuleClaim, Payload: adventureRefusal(6)}},
					map[string]any{"reason": err.Error()}, nil
			}
			capsuleApplied = applied
			saved.WireID = w.role.WireID
			if payload, perr := character.ExperiencePayload(saved); perr == nil {
				expNoti = payload
				w.level = payload[0]
			}
			w.role = saved
		}
		if capsuleApplied {
			st.GrowthCapsuleExp -= uint64(usedCaps) * adventureCapsuleExpPerUnit
			st.GrowthCapsuleClaimed += uint32(usedCaps)
			if err := saveAdventureClub(store, w.account, st); err != nil {
				return nil, nil, err
			}
		}
		plan := make([]outboundPacket, 0, 10)
		if expNoti != nil {
			plan = append(plan, outboundPacket{Name: "adventure_capsule_experience", Kind: 0, ID: 37, Payload: expNoti})
		}
		if w.level > prevLevel {
			plan = w.appendSyncedSkillPackets(plan, w.role, "adventure_capsule_skills_updated", "adventure_capsule_pvp_skills_updated")
			if availBody, qerr := w.availableQuestPayload(ctx); qerr == nil {
				plan = append(plan, outboundPacket{Name: "adventure_capsule_available_quests", Kind: 0, ID: 21, Payload: availBody})
			}
			plan = append(plan, w.onInteractiveEventLevelUp(now)...)
			plan = append(plan, w.checkTitleBookServerConditions(ctx)...)
			plan = append(plan, statusRecalcPacket("adventure_capsule_status_recalculated"))
			collection, _ = buildAdventureCollection(ctx, store, w.account)
		}
		overview := buildAdventureOverviewPayload(store, w.account, w.role.WireID, aradAdventureServerID(w), st, collection, now)
		plan = append(plan,
			outboundPacket{
				Name: "adventure_level_exp_updated",
				Kind: 0,
				ID:   protocol.NotiAdventureLevelExp,
				Payload: protocol.AdventureLevelExpUpdate(
					w.role.WireID, st.ClubLevel, st.ClubExp, adventureNextLevelExp(st.ClubLevel),
					st.GrowthCapsuleExp, st.GrowthCapsuleClaimed, [4]byte{},
				),
			},
			outboundPacket{Name: "adventure_achievements_updated", Kind: 0, ID: protocol.NotiAdventureAchievements, Payload: protocol.EncodeAdventureAchievements(w.explorerAchievementSnapshot(ctx, st.MainChallengeID))},
			outboundPacket{Name: "adventure_overview_updated", Kind: 0, ID: protocol.NotiAdventureOverview, Payload: protocol.AdventureOverviewBody(overview)},
			outboundPacket{Name: "adventure_capsule_claim_ack", Kind: 1, ID: protocol.CmdAdventureCapsuleClaim, Payload: []byte{1}},
		)
		return plan, map[string]any{"capsules": usedCaps, "gain_exp": gainExp, "remaining_capsule_exp": st.GrowthCapsuleExp}, nil

	case protocol.CmdAdventureSpecialShopQuery:
		st.SpecialShopDismissed = true
		if err := saveAdventureClub(store, w.account, st); err != nil {
			return nil, nil, err
		}
		return []outboundPacket{
			{Name: "adventure_special_shop_query_ack", Kind: 1, ID: protocol.CmdAdventureSpecialShopQuery, Payload: []byte{1}},
			{Name: "adventure_special_shop_sync", Kind: 0, ID: protocol.NotiAdventureSpecialShop, Payload: buildSpecialShopPayload(st)},
		}, map[string]any{"enabled": false, "items": len(adventureSpecialShopCatalog)}, nil

	case protocol.CmdAdventureSpecialShopBuy:
		itemID, err := protocol.DecodeAdventureSpecialShopBuy(plaintext)
		if err != nil {
			return []outboundPacket{{Name: "adventure_special_shop_buy_refused", Kind: 1, ID: protocol.CmdAdventureSpecialShopBuy, Payload: adventureRefusal(3)}},
				map[string]any{"reason": err.Error()}, nil
		}
		if st.SpecialShopDismissed {
			return []outboundPacket{{Name: "adventure_special_shop_buy_refused", Kind: 1, ID: protocol.CmdAdventureSpecialShopBuy, Payload: adventureRefusal(0x13)}},
				map[string]any{"reason": "special shop dismissed", "item": itemID}, nil
		}
		var specItem *adventureShopItem
		for i := range adventureSpecialShopCatalog {
			if adventureSpecialShopCatalog[i].ItemTemplate == itemID {
				specItem = &adventureSpecialShopCatalog[i]
				break
			}
		}
		if specItem == nil {
			return []outboundPacket{{Name: "adventure_special_shop_buy_refused", Kind: 1, ID: protocol.CmdAdventureSpecialShopBuy, Payload: adventureRefusal(3)}},
				map[string]any{"reason": "unknown special shop item", "item": itemID}, nil
		}
		if st.SpecialShopPurchases == nil {
			st.SpecialShopPurchases = map[uint32]uint32{}
		}
		bought := st.SpecialShopPurchases[itemID]
		if bought >= specItem.MaxBuy {
			return []outboundPacket{{Name: "adventure_special_shop_buy_refused", Kind: 1, ID: protocol.CmdAdventureSpecialShopBuy, Payload: adventureRefusal(5)}},
				map[string]any{"reason": "special shop limit reached", "item": itemID, "bought": bought}, nil
		}
		if st.ClubLevel < specItem.MinClubLevel {
			return []outboundPacket{{Name: "adventure_special_shop_buy_refused", Kind: 1, ID: protocol.CmdAdventureSpecialShopBuy, Payload: adventureRefusal(4)}},
				map[string]any{"reason": "club level too low", "level": st.ClubLevel, "min": specItem.MinClubLevel}, nil
		}
		if st.AdventureCoins < specItem.Cost {
			return []outboundPacket{{Name: "adventure_special_shop_buy_refused", Kind: 1, ID: protocol.CmdAdventureSpecialShopBuy, Payload: adventureRefusal(6)}},
				map[string]any{"reason": "insufficient adventure coins", "have": st.AdventureCoins, "cost": specItem.Cost}, nil
		}
		bagPackets, applied, err := w.deliverAdventureShopItem(ctx, itemID, 1, rawFrame, now)
		if err != nil {
			return []outboundPacket{{Name: "adventure_special_shop_buy_refused", Kind: 1, ID: protocol.CmdAdventureSpecialShopBuy, Payload: adventureRefusal(7)}},
				map[string]any{"reason": err.Error(), "item": itemID}, nil
		}
		if applied {
			st.AdventureCoins -= specItem.Cost
			st.SpecialShopPurchases[itemID] = bought + 1
			if !specialShopRemainingCount(st) {
				st.SpecialShopDismissed = true
			}
			if err := saveAdventureClub(store, w.account, st); err != nil {
				return nil, nil, err
			}
		}
		overview := buildAdventureOverviewPayload(store, w.account, w.role.WireID, aradAdventureServerID(w), st, collection, now)
		plan := make([]outboundPacket, 0, len(bagPackets)+3)
		plan = append(plan, bagPackets...)
		plan = append(plan,
			outboundPacket{Name: "adventure_overview_updated", Kind: 0, ID: protocol.NotiAdventureOverview, Payload: protocol.AdventureOverviewBody(overview)},
			outboundPacket{Name: "adventure_special_shop_sync", Kind: 0, ID: protocol.NotiAdventureSpecialShop, Payload: buildSpecialShopPayload(st)},
			outboundPacket{Name: "adventure_special_shop_buy_ack", Kind: 1, ID: protocol.CmdAdventureSpecialShopBuy, Payload: []byte{1}},
		)
		return plan, map[string]any{"item": itemID, "cost": specItem.Cost, "coins": st.AdventureCoins, "bought": st.SpecialShopPurchases[itemID], "enabled": !st.SpecialShopDismissed}, nil

	case protocol.CmdAdventureCharOrder:
		_, _, names, derr := protocol.DecodeAdventureCharOrder(plaintext)
		if derr != nil {
			return []outboundPacket{{Name: "adventure_char_order_refused", Kind: 1, ID: protocol.CmdAdventureCharOrder, Payload: adventureRefusal(3)}},
				map[string]any{"reason": derr.Error()}, nil
		}
		if len(names) > 0 {
			st.CharOrder = names
			if err := saveAdventureClub(store, w.account, st); err != nil {
				return nil, nil, err
			}
		}
		return []outboundPacket{
			{Name: "adventure_char_order_ack", Kind: 1, ID: protocol.CmdAdventureCharOrder, Payload: []byte{1}},
		}, map[string]any{"bytes": len(plaintext), "ordered": len(st.CharOrder)}, nil

	case protocol.CmdAdventureWeeklyConfig:
		cols, err := protocol.DecodeAdventureWeeklyConfig(plaintext)
		if err != nil {
			return nil, map[string]any{"bytes": len(plaintext), "reason": err.Error()}, nil
		}
		st.WeeklyDungeonCols = cols
		st.Markers = buildDefaultWeeklyMarkers(cols)
		if err := saveAdventureClub(store, w.account, st); err != nil {
			return nil, nil, err
		}
		overview := buildAdventureOverviewPayload(store, w.account, w.role.WireID, aradAdventureServerID(w), st, collection, now)
		return []outboundPacket{
			{Name: "adventure_overview_updated", Kind: 0, ID: protocol.NotiAdventureOverview, Payload: protocol.AdventureOverviewBody(overview)},
		}, map[string]any{"weekly_cols": cols}, nil

	case protocol.CmdSquadQuery:
		return []outboundPacket{
			{Name: "adventure_squad_query_ack", Kind: 1, ID: protocol.CmdSquadQuery, Payload: []byte{1}},
			{Name: "adventure_squad_clear", Kind: 0, ID: protocol.NotiSquadClear, Payload: nil},
			{Name: "adventure_squad_sync", Kind: 0, ID: protocol.NotiSquadSync, Payload: protocol.SquadSyncPayload(st.SquadCharSlots, st.SquadAPCSlots)},
		}, map[string]any{"char_slots": len(st.SquadCharSlots), "apc_slots": len(st.SquadAPCSlots)}, nil

	case protocol.CmdSquadSave:
		charSlots, apcSlots, serr := protocol.DecodeSquadSave(plaintext)
		if serr != nil {
			return []outboundPacket{{Name: "adventure_squad_save_refused", Kind: 1, ID: protocol.CmdSquadSave, Payload: adventureRefusal(3)}},
				map[string]any{"reason": serr.Error()}, nil
		}
		chars, cerr := store.Characters(ctx, w.account)
		if cerr != nil {
			return nil, nil, cerr
		}
		seenChar := map[byte]bool{}
		seenAPC := map[byte]bool{}
		charIDs := make([]int64, 3)
		for _, cs := range charSlots {
			if seenChar[cs.SlotIdx] || int(cs.SlotIdx) >= len(chars) {
				return []outboundPacket{{Name: "adventure_squad_save_refused", Kind: 1, ID: protocol.CmdSquadSave, Payload: adventureRefusal(3)}},
					map[string]any{"reason": "invalid or duplicate squad character slot", "slot": cs.SlotIdx}, nil
			}
			seenChar[cs.SlotIdx] = true
			if cs.SlotType >= 1 && cs.SlotType <= 3 {
				charIDs[cs.SlotType-1] = chars[cs.SlotIdx].ID
			}
		}
		for _, as := range apcSlots {
			if seenAPC[as.SlotIdx] {
				return []outboundPacket{{Name: "adventure_squad_save_refused", Kind: 1, ID: protocol.CmdSquadSave, Payload: adventureRefusal(3)}},
					map[string]any{"reason": "duplicate squad apc slot", "apc": as.SlotIdx}, nil
			}
			seenAPC[as.SlotIdx] = true
		}
		st.SquadRaw = append([]byte(nil), plaintext...)
		st.SquadCharSlots = charSlots
		st.SquadAPCSlots = apcSlots
		st.SquadCharIDs = charIDs
		if err := saveAdventureClub(store, w.account, st); err != nil {
			return nil, nil, err
		}
		return []outboundPacket{
			{Name: "adventure_squad_save_ack", Kind: 1, ID: protocol.CmdSquadSave, Payload: []byte{1}},
			{Name: "adventure_squad_clear", Kind: 0, ID: protocol.NotiSquadClear, Payload: nil},
			{Name: "adventure_squad_sync", Kind: 0, ID: protocol.NotiSquadSync, Payload: protocol.SquadSyncPayload(st.SquadCharSlots, st.SquadAPCSlots)},
		}, map[string]any{"bytes": len(plaintext), "char_slots": len(st.SquadCharSlots), "apc_slots": len(st.SquadAPCSlots)}, nil

	case protocol.CmdAdventureMainChallengeSet:
		challengeID, derr := protocol.DecodeAdventureMainChallengeSet(plaintext)
		if derr != nil || !isValidExplorerMainChallenge(challengeID) {
			return []outboundPacket{{Name: "adventure_main_challenge_refused", Kind: 1, ID: protocol.CmdAdventureMainChallengeSet, Payload: adventureRefusal(1)}},
				map[string]any{"reason": "invalid main challenge id", "challenge_id": challengeID}, nil
		}
		st.MainChallengeID = challengeID
		if err := saveAdventureClub(store, w.account, st); err != nil {
			return nil, nil, err
		}
		return []outboundPacket{
			{Name: "adventure_achievements_updated", Kind: 0, ID: protocol.NotiAdventureAchievements, Payload: protocol.EncodeAdventureAchievements(w.explorerAchievementSnapshot(ctx, st.MainChallengeID))},
			{Name: "adventure_main_challenge_ack", Kind: 1, ID: protocol.CmdAdventureMainChallengeSet, Payload: protocol.AdventureMainChallengeSetAck(challengeID)},
		}, map[string]any{"main_challenge": challengeID}, nil

	case protocol.CmdAradAdventureSubjugDispatch:
		conquerID, dungeonID, parties, derr := protocol.DecodeAradAdventureSubjugDispatch(plaintext)
		if derr != nil || (conquerID != 1 && conquerID != 2) {
			return []outboundPacket{{Name: "arad_subjug_dispatch_refused", Kind: 1, ID: protocol.CmdAradAdventureSubjugDispatch, Payload: adventureRefusal(3)}},
				map[string]any{"reason": "invalid subjugation dispatch payload", "err": derr, "conquer_id": conquerID}, nil
		}
		if cur := activeConquerTab(st); cur != 0 && cur != conquerID {
			return []outboundPacket{{Name: "arad_subjug_dispatch_refused", Kind: 1, ID: protocol.CmdAradAdventureSubjugDispatch, Payload: adventureRefusal(3)}},
				map[string]any{"reason": "another subjugation region is active", "active_tab": cur, "conquer_id": conquerID}, nil
		}
		tabIdx := int(conquerID - 1)
		var matched *protocol.AradAdventureSlotState
		for i := 0; i < protocol.AradAdventureSlotsPerTab; i++ {
			if st.AradTabs[tabIdx].Slots[i].AreaID == dungeonID {
				matched = &st.AradTabs[tabIdx].Slots[i]
				break
			}
		}
		if matched == nil || matched.State != 0 {
			return []outboundPacket{{Name: "arad_subjug_dispatch_refused", Kind: 1, ID: protocol.CmdAradAdventureSubjugDispatch, Payload: adventureRefusal(3)}},
				map[string]any{"reason": "slot unavailable", "conquer_id": conquerID, "dungeon_id": dungeonID}, nil
		}
		if !aradPartyHasMember(parties) {
			return []outboundPacket{{Name: "arad_subjug_dispatch_refused", Kind: 1, ID: protocol.CmdAradAdventureSubjugDispatch, Payload: adventureRefusal(3)}},
				map[string]any{"reason": "empty subjugation party", "conquer_id": conquerID, "dungeon_id": dungeonID}, nil
		}
		newMembers := aradPartyMemberIDs(parties)
		busy := map[uint32]bool{}
		for i := 0; i < protocol.AradAdventureSlotsPerTab; i++ {
			if st.AradTabs[tabIdx].Slots[i].State == 1 {
				for _, mid := range aradPartyMemberIDs(st.AradTabs[tabIdx].Slots[i].Parties) {
					busy[mid] = true
				}
			}
		}
		for _, mid := range newMembers {
			if busy[mid] {
				return []outboundPacket{{Name: "arad_subjug_dispatch_refused", Kind: 1, ID: protocol.CmdAradAdventureSubjugDispatch, Payload: adventureRefusal(3)}},
					map[string]any{"reason": "member already deployed", "member_id": mid}, nil
			}
		}
		capKey, maxCap, _ := aradSubjugCapInfo(dungeonID)
		if maxCap > 0 {
			if st.AradSubjugWeeklyUsed == nil {
				st.AradSubjugWeeklyUsed = map[uint32]uint32{}
			}
			if st.AradSubjugWeeklyUsed[capKey] >= maxCap {
				return []outboundPacket{{Name: "arad_subjug_dispatch_refused", Kind: 1, ID: protocol.CmdAradAdventureSubjugDispatch, Payload: adventureRefusal(3)}},
					map[string]any{"reason": "weekly entrance limit reached", "dungeon_id": dungeonID, "used": st.AradSubjugWeeklyUsed[capKey], "max": maxCap}, nil
			}
			st.AradSubjugWeeklyUsed[capKey]++
		}
		chars, _ := store.Characters(ctx, w.account)
		var eq *inventory.EquipmentCatalog
		if w.characters != nil {
			eq = w.characters.Equipment
		}
		nowUnix := uint32(now.Unix())
		endUnix := nowUnix + aradAdventureSlotDurationS
		matched.StartTime = nowUnix
		matched.EndTime = endUnix
		matched.RewardCnt = 0
		matched.Extra = endUnix
		matched.PartyPower = computeAradPartyPower(st, chars, eq, parties, matched.Traits)
		matched.State = 1
		matched.Parties = parties
		clearAradSubjugSlotRewards(matched)
		st.AradActiveConquerTab = conquerID
		if err := saveAdventureClub(store, w.account, st); err != nil {
			return nil, nil, err
		}
		return []outboundPacket{
			{Name: "arad_adventure_board_updated", Kind: 0, ID: protocol.NotiAradAdventureBoard, Payload: protocol.EncodeAradAdventureBoard(activeConquerTab(st), st.AradTabs)},
			{Name: "arad_adventure_mercs_updated", Kind: 0, ID: protocol.NotiAradAdventureMercs, Payload: protocol.EncodeAradAdventureMercs(buildAradAdventureMercEntries(st, collection))},
			{Name: "arad_subjug_dispatch_ack", Kind: 1, ID: protocol.CmdAradAdventureSubjugDispatch, Payload: []byte{1}},
		}, map[string]any{"conquer_id": conquerID, "dungeon_id": dungeonID, "end_time": matched.EndTime}, nil

	case protocol.CmdAradAdventureSubjugStart:
		serverID, charID, mercUID, derr := protocol.DecodeAradAdventureSubjugStart(plaintext)
		if derr != nil {
			return []outboundPacket{{Name: "arad_subjug_start_refused", Kind: 1, ID: protocol.CmdAradAdventureSubjugStart, Payload: adventureRefusal(1)}},
				map[string]any{"reason": derr.Error()}, nil
		}
		if mercUID > 0 {
			found := false
			var milestone, rewardCoins, oldCoins, newCoins uint32
			for i := range st.AradMercs {
				if st.AradMercs[i].UID != mercUID {
					continue
				}
				found = true
				grade := st.AradMercs[i].Grade
				if grade >= uint32(len(aradMercGradeAntievil)) {
					grade = uint32(len(aradMercGradeAntievil) - 1)
				}
				st.AradMercs[i].Level, st.AradMercs[i].Exp = aradNormalizeLevelExp(grade, st.AradMercs[i].Level, st.AradMercs[i].Exp)
				milestone, rewardCoins = aradNextLevelReward(grade, st.AradMercs[i].Level, st.AradMercs[i].PromoteTier)
				if milestone == 0 || rewardCoins == 0 {
					return []outboundPacket{{Name: "arad_subjug_start_refused", Kind: 1, ID: protocol.CmdAradAdventureSubjugStart, Payload: adventureRefusal(3)}},
						map[string]any{"merc_uid": mercUID, "reason": "no_unclaimed_level_reward"}, nil
				}
				if st.AdventureCoins+rewardCoins > adventureCoinMaxPoints {
					return []outboundPacket{{Name: "arad_subjug_start_refused", Kind: 1, ID: protocol.CmdAradAdventureSubjugStart, Payload: adventureRefusal(0x111)}},
						map[string]any{"merc_uid": mercUID, "reason": "adventure_coin_cap_reached"}, nil
				}
				oldCoins, newCoins = grantAdventureCoins(&st, rewardCoins)
				st.AradMercs[i].PromoteTier = milestone
				if st.AradMercs[i].Power == 0 {
					st.AradMercs[i].Power = aradMercGradeAntievil[grade]
				}
				if err := saveAdventureClub(store, w.account, st); err != nil {
					return nil, nil, err
				}
				break
			}
			if !found {
				return []outboundPacket{{Name: "arad_subjug_start_refused", Kind: 1, ID: protocol.CmdAradAdventureSubjugStart, Payload: adventureRefusal(3)}},
					map[string]any{"merc_uid": mercUID, "reason": "merc_not_found"}, nil
			}
			overview := buildAdventureOverviewPayload(store, w.account, w.role.WireID, aradAdventureServerID(w), st, collection, now)
			plan := make([]outboundPacket, 0, 6)
			plan = append(plan,
				outboundPacket{Name: "arad_adventure_merc_list_updated", Kind: 0, ID: protocol.NotiAradAdventureMercList, Payload: protocol.EncodeAradAdventureMercList(0, buildAradAdventureMercListRecords(st))},
				outboundPacket{Name: "arad_adventure_summon_info_updated", Kind: 0, ID: protocol.NotiAradAdventureSummonInfo, Payload: buildAradAdventureSummonInfoPayload(st)},
				outboundPacket{Name: "arad_adventure_board_updated", Kind: 0, ID: protocol.NotiAradAdventureBoard, Payload: protocol.EncodeAradAdventureBoard(activeConquerTab(st), st.AradTabs)},
			)
			if newCoins > oldCoins {
				plan = append(plan, outboundPacket{
					Name:    "adventure_coin_toast",
					Kind:    0,
					ID:      protocol.NotiAdventureShopToast,
					Payload: protocol.AdventureShopToast(oldCoins, newCoins, adventureCoinShopIdx),
				})
			}
			plan = append(plan,
				outboundPacket{Name: "adventure_overview_updated", Kind: 0, ID: protocol.NotiAdventureOverview, Payload: protocol.AdventureOverviewBody(overview)},
				outboundPacket{Name: "arad_subjug_start_ack", Kind: 1, ID: protocol.CmdAradAdventureSubjugStart, Payload: []byte{1}},
			)
			return plan, map[string]any{"server": serverID, "char_id": charID, "merc_uid": mercUID, "reward_level": milestone, "coins_granted": newCoins - oldCoins}, nil
		}
		if charID > 0 && store != nil {
			chars, cerr := store.Characters(ctx, w.account)
			if cerr != nil {
				return nil, nil, cerr
			}
			found := false
			var milestone, rewardCoins, oldCoins, newCoins uint32
			for _, ch := range chars {
				if uint32(ch.ID) != charID {
					continue
				}
				found = true
				var cs character.State
				_ = json.Unmarshal(ch.State, &cs)
				curLv := aradClampLevel(uint32(cs.Level))
				if st.AradCharOverrides == nil {
					st.AradCharOverrides = map[uint32]persistedAradCharOverride{}
				}
				ov := st.AradCharOverrides[charID]
				if ovLv := aradClampLevel(ov.Level); ov.Level > 0 && ovLv > curLv {
					curLv = ovLv
				}
				milestone, rewardCoins = aradNextLevelReward(aradAdvGradeAdventure, curLv, ov.PromoteTier)
				if milestone == 0 || rewardCoins == 0 {
					return []outboundPacket{{Name: "arad_subjug_start_refused", Kind: 1, ID: protocol.CmdAradAdventureSubjugStart, Payload: adventureRefusal(3)}},
						map[string]any{"char_id": charID, "reason": "no_unclaimed_level_reward"}, nil
				}
				if st.AdventureCoins >= adventureCoinMaxPoints {
					return []outboundPacket{{Name: "arad_subjug_start_refused", Kind: 1, ID: protocol.CmdAradAdventureSubjugStart, Payload: adventureRefusal(0x111)}},
						map[string]any{"char_id": charID, "reason": "adventure_coin_cap_reached"}, nil
				}
				oldCoins, newCoins = grantAdventureCoins(&st, rewardCoins)
				ov.Level, ov.Exp = aradNormalizeLevelExp(aradAdvGradeAdventure, curLv, ov.Exp)
				ov.PromoteTier = milestone
				st.AradCharOverrides[charID] = ov
				if err := saveAdventureClub(store, w.account, st); err != nil {
					return nil, nil, err
				}
				break
			}
			if !found {
				return []outboundPacket{{Name: "arad_subjug_start_refused", Kind: 1, ID: protocol.CmdAradAdventureSubjugStart, Payload: adventureRefusal(3)}},
					map[string]any{"char_id": charID, "reason": "char_not_found"}, nil
			}
			srv := serverID
			if srv == 0 {
				srv = aradAdventureServerID(w)
			}
			var eq *inventory.EquipmentCatalog
			if w.characters != nil {
				eq = w.characters.Equipment
			}
			overview := buildAdventureOverviewPayload(store, w.account, w.role.WireID, srv, st, collection, now)
			plan := make([]outboundPacket, 0, 6)
			plan = append(plan,
				outboundPacket{Name: "arad_adventure_char_list_updated", Kind: 0, ID: protocol.NotiAradAdventureCharList, Payload: protocol.EncodeAradAdventureMercList(0, buildAradAdventureCharListRecords(ctx, store, w.account, srv, eq, st))},
				outboundPacket{Name: "arad_adventure_summon_info_updated", Kind: 0, ID: protocol.NotiAradAdventureSummonInfo, Payload: buildAradAdventureSummonInfoPayload(st)},
				outboundPacket{Name: "arad_adventure_board_updated", Kind: 0, ID: protocol.NotiAradAdventureBoard, Payload: protocol.EncodeAradAdventureBoard(activeConquerTab(st), st.AradTabs)},
			)
			if newCoins > oldCoins {
				plan = append(plan, outboundPacket{
					Name:    "adventure_coin_toast",
					Kind:    0,
					ID:      protocol.NotiAdventureShopToast,
					Payload: protocol.AdventureShopToast(oldCoins, newCoins, adventureCoinShopIdx),
				})
			}
			plan = append(plan,
				outboundPacket{Name: "adventure_overview_updated", Kind: 0, ID: protocol.NotiAdventureOverview, Payload: protocol.AdventureOverviewBody(overview)},
				outboundPacket{Name: "arad_subjug_start_ack", Kind: 1, ID: protocol.CmdAradAdventureSubjugStart, Payload: []byte{1}},
			)
			return plan, map[string]any{"server": srv, "char_id": charID, "merc_uid": mercUID, "reward_level": milestone, "coins_granted": newCoins - oldCoins}, nil
		}
		return []outboundPacket{{Name: "arad_subjug_start_refused", Kind: 1, ID: protocol.CmdAradAdventureSubjugStart, Payload: adventureRefusal(3)}},
			map[string]any{"server": serverID, "char_id": charID, "merc_uid": mercUID, "reason": "missing_target"}, nil

	case protocol.CmdAradAdventureSubjugStop:
		tabID, areaID, derr := protocol.DecodeAradAdventureSubjugPair(plaintext)
		if derr == nil {
			for t := 0; t < 2; t++ {
				if st.AradTabs[t].TabID != tabID && tabID != 0 {
					continue
				}
				for i := 0; i < protocol.AradAdventureSlotsPerTab; i++ {
					slot := &st.AradTabs[t].Slots[i]
					if slot.AreaID == areaID {
						if slot.State == 1 {
							if capKey, _, _ := aradSubjugCapInfo(areaID); capKey != 0 && st.AradSubjugWeeklyUsed != nil && st.AradSubjugWeeklyUsed[capKey] > 0 {
								st.AradSubjugWeeklyUsed[capKey]--
							}
						}
						slot.State = 0
						slot.StartTime = 0
						slot.EndTime = 0
						slot.RewardCnt = 0
						slot.Extra = 0
						slot.PartyPower = 0
						slot.Parties = [protocol.AradAdventurePartyBlobSize]byte{}
						clearAradSubjugSlotRewards(slot)
					}
				}
			}
			st.AradActiveConquerTab = activeConquerTab(st)
			_ = saveAdventureClub(store, w.account, st)
		}
		return []outboundPacket{
			{Name: "arad_adventure_board_updated", Kind: 0, ID: protocol.NotiAradAdventureBoard, Payload: protocol.EncodeAradAdventureBoard(activeConquerTab(st), st.AradTabs)},
			{Name: "arad_adventure_mercs_updated", Kind: 0, ID: protocol.NotiAradAdventureMercs, Payload: protocol.EncodeAradAdventureMercs(buildAradAdventureMercEntries(st, collection))},
			{Name: "arad_subjug_stop_ack", Kind: 1, ID: protocol.CmdAradAdventureSubjugStop, Payload: []byte{1}},
		}, map[string]any{"tab": tabID, "area": areaID}, nil

	case protocol.CmdAradAdventureSubjugClaim:
		tabID, areaID, derr := protocol.DecodeAradAdventureSubjugPair(plaintext)
		if derr != nil {
			return []outboundPacket{{Name: "arad_subjug_claim_refused", Kind: 1, ID: protocol.CmdAradAdventureSubjugClaim, Payload: adventureRefusal(3)}},
				map[string]any{"reason": derr.Error()}, nil
		}
		var (
			matchedSlots   []*protocol.AradAdventureSlotState
			claimedRewards [][2]uint32
		)
		for t := 0; t < 2; t++ {
			if st.AradTabs[t].TabID != tabID && tabID != 0 {
				continue
			}
			for i := 0; i < protocol.AradAdventureSlotsPerTab; i++ {
				slot := &st.AradTabs[t].Slots[i]
				// Only allow claiming completed slots (State == 2); reject still-running State == 1.
				if slot.AreaID == areaID && slot.State == 2 {
					matchedSlots = append(matchedSlots, slot)
					claimedRewards = append(claimedRewards, collectAradSubjugSlotRewards(*slot)...)
				}
			}
		}
		if len(matchedSlots) == 0 {
			return []outboundPacket{{Name: "arad_subjug_claim_refused", Kind: 1, ID: protocol.CmdAradAdventureSubjugClaim, Payload: adventureRefusal(4)}},
				map[string]any{"tab": tabID, "area": areaID, "reason": "no completed subjugation slot"}, nil
		}
		// Deliver rewards BEFORE clearing slot state so bag-full errors never destroy rewards.
		var bagPackets []outboundPacket
		if w.loot != nil && len(claimedRewards) > 0 {
			bp, _, berr := w.deliverAdventureSubjugRewards(ctx, claimedRewards, rawFrame, now)
			if berr != nil {
				return []outboundPacket{{Name: "arad_subjug_claim_refused", Kind: 1, ID: protocol.CmdAradAdventureSubjugClaim, Payload: adventureRefusal(7)}},
					map[string]any{"tab": tabID, "area": areaID, "reason": berr.Error()}, nil
			}
			bagPackets = bp
		}
		chars, _ := store.Characters(ctx, w.account)
		for _, slot := range matchedSlots {
			grantAradPartyExp(&st, chars, slot.Parties, 150)
			slot.State = 0
			slot.StartTime = 0
			slot.EndTime = 0
			slot.RewardCnt = 0
			slot.Extra = 0
			slot.PartyPower = 0
			slot.Parties = [protocol.AradAdventurePartyBlobSize]byte{}
			clearAradSubjugSlotRewards(slot)
			slot.ClearCount++
			slot.ClearStatus = 1
		}
		st.AradActiveConquerTab = activeConquerTab(st)
		st.AradTotalRuns++
		oldCoins, newCoins := grantAdventureCoins(&st, aradAdventureSubjugCoins)
		curDay := adventureDayKey(now)
		if st.SpecialShopDismissed && st.SpecialShopDayKey != curDay {
			st.SpecialShopDismissed = false
			st.SpecialShopPurchases = nil
			st.SpecialShopDayKey = curDay
		}
		if err := saveAdventureClub(store, w.account, st); err != nil {
			return nil, nil, err
		}
		claimed := true
		overview := buildAdventureOverviewPayload(store, w.account, w.role.WireID, aradAdventureServerID(w), st, collection, now)
		plan := make([]outboundPacket, 0, len(bagPackets)+8)
		plan = append(plan, bagPackets...)
		if newCoins > oldCoins {
			plan = append(plan, outboundPacket{
				Name:    "adventure_coin_toast",
				Kind:    0,
				ID:      protocol.NotiAdventureShopToast,
				Payload: protocol.AdventureShopToast(oldCoins, newCoins, adventureCoinShopIdx),
			})
		}
		plan = append(plan,
			outboundPacket{Name: "arad_adventure_board_updated", Kind: 0, ID: protocol.NotiAradAdventureBoard, Payload: protocol.EncodeAradAdventureBoard(activeConquerTab(st), st.AradTabs)},
			outboundPacket{Name: "arad_adventure_mercs_updated", Kind: 0, ID: protocol.NotiAradAdventureMercs, Payload: protocol.EncodeAradAdventureMercs(buildAradAdventureMercEntries(st, collection))},
			outboundPacket{Name: "adventure_special_shop_sync", Kind: 0, ID: protocol.NotiAdventureSpecialShop, Payload: buildSpecialShopPayload(st)},
			outboundPacket{Name: "adventure_achievements_updated", Kind: 0, ID: protocol.NotiAdventureAchievements, Payload: protocol.EncodeAdventureAchievements(w.explorerAchievementSnapshot(ctx, st.MainChallengeID))},
			outboundPacket{Name: "adventure_overview_updated", Kind: 0, ID: protocol.NotiAdventureOverview, Payload: protocol.AdventureOverviewBody(overview)},
			outboundPacket{Name: "arad_subjug_claim_ack", Kind: 1, ID: protocol.CmdAradAdventureSubjugClaim, Payload: []byte{1}},
		)
		return plan, map[string]any{"tab": tabID, "area": areaID, "claimed": claimed, "coins": st.AdventureCoins}, nil

	case protocol.CmdAradAdventureBattleStart:
		regionID, dungeonID, mode, berr := protocol.DecodeAradAdventureBattleStart(plaintext)
		if berr != nil {
			return []outboundPacket{{Name: "arad_battle_start_refused", Kind: 1, ID: protocol.CmdAradAdventureBattleStart, Payload: adventureRefusal(3)}},
				map[string]any{"reason": berr.Error()}, nil
		}
		isLimit := dungeonID >= 20001 && dungeonID <= 20032
		if isLimit {
			if st.AradLimitDailyCleared >= 1 {
				return []outboundPacket{{Name: "arad_battle_start_refused", Kind: 1, ID: protocol.CmdAradAdventureBattleStart, Payload: adventureRefusal(5)}},
					map[string]any{"reason": "daily limit dungeon cap reached", "dungeon": dungeonID}, nil
			}
		} else if regionID >= 1 && regionID <= 8 {
			normalOpen, hardOpen := aradAdventureOpenRegions(st)
			idx := int(regionID - 1)
			if dungeonID >= 10001 && dungeonID < 20000 {
				if hardOpen < regionID {
					return []outboundPacket{{Name: "arad_battle_start_refused", Kind: 1, ID: protocol.CmdAradAdventureBattleStart, Payload: adventureRefusal(4)}},
						map[string]any{"reason": "hard region locked", "region": regionID, "open": hardOpen}, nil
				}
				stage := (dungeonID-10001)%50 + 1
				if stage > st.AradHardClearStages[idx]+1 {
					return []outboundPacket{{Name: "arad_battle_start_refused", Kind: 1, ID: protocol.CmdAradAdventureBattleStart, Payload: adventureRefusal(4)}},
						map[string]any{"reason": "hard stage locked", "stage": stage, "cleared": st.AradHardClearStages[idx]}, nil
				}
			} else if dungeonID > 0 && dungeonID < 10000 {
				if normalOpen < regionID {
					return []outboundPacket{{Name: "arad_battle_start_refused", Kind: 1, ID: protocol.CmdAradAdventureBattleStart, Payload: adventureRefusal(4)}},
						map[string]any{"reason": "region locked", "region": regionID, "open": normalOpen}, nil
				}
				stage := (dungeonID-1)%50 + 1
				if stage > st.AradNormalClearStages[idx]+1 {
					return []outboundPacket{{Name: "arad_battle_start_refused", Kind: 1, ID: protocol.CmdAradAdventureBattleStart, Payload: adventureRefusal(4)}},
						map[string]any{"reason": "normal stage locked", "stage": stage, "cleared": st.AradNormalClearStages[idx]}, nil
				}
			}
		}
		st.AradActiveBattleRegion = regionID
		st.AradActiveBattleDungeon = dungeonID
		st.AradActiveBattleStartUnix = uint32(now.Unix())
		if err := saveAdventureClub(store, w.account, st); err != nil {
			return nil, nil, err
		}
		return []outboundPacket{
			{Name: "arad_adventure_regions_updated", Kind: 0, ID: protocol.NotiAradAdventureRegions, Payload: buildAradAdventureRegionsPayload(st)},
			{Name: "arad_adventure_board_updated", Kind: 0, ID: protocol.NotiAradAdventureBoard, Payload: protocol.EncodeAradAdventureBoard(activeConquerTab(st), st.AradTabs)},
			{Name: "arad_adventure_mercs_updated", Kind: 0, ID: protocol.NotiAradAdventureMercs, Payload: protocol.EncodeAradAdventureMercs(buildAradAdventureMercEntries(st, collection))},
			{Name: "arad_battle_start_ack", Kind: 1, ID: protocol.CmdAradAdventureBattleStart, Payload: []byte{1}},
		}, map[string]any{"region": regionID, "dungeon": dungeonID, "mode": mode, "runs": st.AradTotalRuns}, nil

	case protocol.CmdAradAdventureBattleClaim:
		result, hasPayload := protocol.DecodeAradAdventureBattleEnd(plaintext)
		if st.AradActiveBattleDungeon == 0 {
			return []outboundPacket{{Name: "arad_battle_claim_refused", Kind: 1, ID: protocol.CmdAradAdventureBattleClaim, Payload: adventureRefusal(4)}},
				map[string]any{"reason": "no active battle"}, nil
		}
		nowUnix := uint32(now.Unix())
		elapsedSec := uint32(30)
		if st.AradActiveBattleStartUnix > 0 && nowUnix > st.AradActiveBattleStartUnix {
			diff := nowUnix - st.AradActiveBattleStartUnix
			if diff > 3600 {
				diff = 3600
			}
			elapsedSec = diff
		}
		regionID := st.AradActiveBattleRegion
		dungeonID := st.AradActiveBattleDungeon
		if hasPayload && result == 0 {
			st.AradActiveBattleRegion = 0
			st.AradActiveBattleDungeon = 0
			st.AradActiveBattleStartUnix = 0
			if err := saveAdventureClub(store, w.account, st); err != nil {
				return nil, nil, err
			}
			return []outboundPacket{
				{Name: "arad_adventure_regions_updated", Kind: 0, ID: protocol.NotiAradAdventureRegions, Payload: buildAradAdventureRegionsPayload(st)},
				{Name: "arad_adventure_board_updated", Kind: 0, ID: protocol.NotiAradAdventureBoard, Payload: protocol.EncodeAradAdventureBoard(activeConquerTab(st), st.AradTabs)},
				{Name: "arad_battle_claim_ack", Kind: 1, ID: protocol.CmdAradAdventureBattleClaim, Payload: protocol.AradAdventureBattleClaimAck(0, 0, elapsedSec, 0, st.AdventureCoins, 0)},
			}, map[string]any{"region": regionID, "dungeon": dungeonID, "win": false, "elapsed": elapsedSec}, nil
		}

		var (
			oldCoins, newCoins uint32
			earnedCoins        uint32
			isFirst            byte
		)
		if aradAdventureRewardClaimOnce(ctx, store, w.role, cmdID, rawFrame) {
			st.AradTotalRuns++
			reward := aradAdventureBattleCoins
			if dungeonID >= 20001 && dungeonID <= 20032 {
				st.AradLimitDailyCleared++
				reward = 60
				isFirst = 1
			} else if regionID >= 1 && regionID <= 8 {
				idx := int(regionID - 1)
				if dungeonID >= 10001 && dungeonID < 20000 {
					stage := (dungeonID-10001)%50 + 1
					if stage > st.AradHardClearStages[idx] {
						st.AradHardClearStages[idx] = stage
						isFirst = 1
					}
				} else if dungeonID > 0 {
					stage := (dungeonID-1)%50 + 1
					if stage > st.AradNormalClearStages[idx] {
						st.AradNormalClearStages[idx] = stage
						isFirst = 1
					}
				}
			}
			oldCoins, newCoins = grantAdventureCoins(&st, reward)
			earnedCoins = reward
			curDay := adventureDayKey(now)
			if st.SpecialShopDismissed && st.SpecialShopDayKey != curDay {
				st.SpecialShopDismissed = false
				st.SpecialShopPurchases = nil
				st.SpecialShopDayKey = curDay
			}
			st.AradActiveBattleRegion = 0
			st.AradActiveBattleDungeon = 0
			st.AradActiveBattleStartUnix = 0
			if err := saveAdventureClub(store, w.account, st); err != nil {
				return nil, nil, err
			}
		}
		overview := buildAdventureOverviewPayload(store, w.account, w.role.WireID, aradAdventureServerID(w), st, collection, now)
		plan := make([]outboundPacket, 0, 7)
		if newCoins > oldCoins {
			plan = append(plan, outboundPacket{
				Name:    "adventure_coin_toast",
				Kind:    0,
				ID:      protocol.NotiAdventureShopToast,
				Payload: protocol.AdventureShopToast(oldCoins, newCoins, adventureCoinShopIdx),
			})
		}
		plan = append(plan,
			outboundPacket{Name: "arad_adventure_regions_updated", Kind: 0, ID: protocol.NotiAradAdventureRegions, Payload: buildAradAdventureRegionsPayload(st)},
			outboundPacket{Name: "adventure_special_shop_sync", Kind: 0, ID: protocol.NotiAdventureSpecialShop, Payload: buildSpecialShopPayload(st)},
			outboundPacket{Name: "arad_adventure_board_updated", Kind: 0, ID: protocol.NotiAradAdventureBoard, Payload: protocol.EncodeAradAdventureBoard(activeConquerTab(st), st.AradTabs)},
			outboundPacket{Name: "adventure_overview_updated", Kind: 0, ID: protocol.NotiAdventureOverview, Payload: protocol.AdventureOverviewBody(overview)},
			outboundPacket{Name: "arad_battle_claim_ack", Kind: 1, ID: protocol.CmdAradAdventureBattleClaim, Payload: protocol.AradAdventureBattleClaimAck(1, isFirst, elapsedSec, earnedCoins, st.AdventureCoins, 0)},
		)
		return plan, map[string]any{"region": regionID, "dungeon": dungeonID, "win": true, "elapsed": elapsedSec, "coins": st.AdventureCoins, "limit_cleared": st.AradLimitDailyCleared}, nil

	case protocol.CmdAradAdventurePartySet:
		abilityIdx, targetLevel, derr := protocol.DecodeAradAdventureAbility(plaintext)
		if derr == nil {
			if abilityIdx == 4 {
				st.AradAbilityLevels = [4]uint32{}
			} else if abilityIdx < 4 {
				var otherSpent uint32
				for i := 0; i < 4; i++ {
					if uint32(i) != abilityIdx {
						lv := st.AradAbilityLevels[i]
						if lv > protocol.AradAdventureAbilityMaxLevel {
							lv = protocol.AradAdventureAbilityMaxLevel
						}
						otherSpent += lv
					}
				}
				total := aradAbilityTotalPoints(st)
				var maxAllowed uint32
				if total > otherSpent {
					maxAllowed = total - otherSpent
				}
				if maxAllowed > protocol.AradAdventureAbilityMaxLevel {
					maxAllowed = protocol.AradAdventureAbilityMaxLevel
				}
				if targetLevel > maxAllowed {
					targetLevel = maxAllowed
				}
				st.AradAbilityLevels[abilityIdx] = targetLevel
			}
			_ = saveAdventureClub(store, w.account, st)
		}
		return []outboundPacket{
			{Name: "arad_adventure_abilities_updated", Kind: 0, ID: protocol.NotiAradAdventureAbilities, Payload: buildAradAdventureAbilitiesPayload(st)},
			{Name: "arad_adventure_board_updated", Kind: 0, ID: protocol.NotiAradAdventureBoard, Payload: protocol.EncodeAradAdventureBoard(activeConquerTab(st), st.AradTabs)},
			{Name: "arad_ability_ack", Kind: 1, ID: cmdID, Payload: protocol.AradAdventureAbilityAck(abilityIdx)},
		}, map[string]any{"ability_idx": abilityIdx, "target_level": targetLevel}, nil

	case protocol.CmdAradAdventureFormation:
		st.AradFormation = append([]byte(nil), plaintext...)
		var presetIdx uint32
		if len(plaintext) >= protocol.AradAdventurePresetSize {
			presetIdx = binary.LittleEndian.Uint32(plaintext[0:4])
			if presetIdx < 10 {
				presets := ensureAradPresets(&st)
				if int(presetIdx) >= len(presets) {
					for len(presets) <= int(presetIdx) {
						var blank [protocol.AradAdventurePresetSize]byte
						idx := uint32(len(presets))
						binary.LittleEndian.PutUint32(blank[0:4], idx)
						copy(blank[4:24], fmt.Sprintf("Preset %d", idx+1))
						presets = append(presets, blank)
					}
				}
				var entry [protocol.AradAdventurePresetSize]byte
				copy(entry[:], plaintext[:protocol.AradAdventurePresetSize])
				binary.LittleEndian.PutUint32(entry[0:4], presetIdx)
				hasName := false
				for _, b := range entry[4:25] {
					if b != 0 {
						hasName = true
						break
					}
				}
				if !hasName {
					copy(entry[4:25], presets[presetIdx][4:25])
				}
				presets[presetIdx] = entry
				raw := make([][]byte, len(presets))
				for i := range presets {
					b := make([]byte, protocol.AradAdventurePresetSize)
					copy(b, presets[i][:])
					raw[i] = b
				}
				st.AradPresets = raw
			}
		}
		_ = saveAdventureClub(store, w.account, st)
		return []outboundPacket{
			{Name: "arad_adventure_presets_updated", Kind: 0, ID: protocol.NotiAradAdventurePresets, Payload: buildAradAdventurePresetsPayload(st)},
			{Name: "arad_adventure_board_updated", Kind: 0, ID: protocol.NotiAradAdventureBoard, Payload: protocol.EncodeAradAdventureBoard(activeConquerTab(st), st.AradTabs)},
			{Name: "arad_formation_ack", Kind: 1, ID: cmdID, Payload: []byte{1}},
		}, map[string]any{"bytes": len(plaintext), "preset_idx": presetIdx}, nil

	case protocol.CmdAradAdventureMercRecruit:
		presetIdx, name, derr := protocol.DecodeAradAdventurePresetRename(plaintext)
		if derr != nil || presetIdx >= 10 {
			return []outboundPacket{{Name: "arad_preset_rename_refused", Kind: 1, ID: cmdID, Payload: adventureRefusal(3)}},
				map[string]any{"reason": "invalid preset rename payload", "preset_idx": presetIdx, "err": derr}, nil
		}
		presets := ensureAradPresets(&st)
		for len(presets) <= int(presetIdx) {
			var blank [protocol.AradAdventurePresetSize]byte
			idx := uint32(len(presets))
			binary.LittleEndian.PutUint32(blank[0:4], idx)
			copy(blank[4:24], fmt.Sprintf("Preset %d", idx+1))
			presets = append(presets, blank)
		}
		for i := 4; i < 25; i++ {
			presets[presetIdx][i] = 0
		}
		nameBytes := []byte(strings.TrimSpace(name))
		if len(nameBytes) > 20 {
			nameBytes = nameBytes[:20]
		}
		copy(presets[presetIdx][4:24], nameBytes)
		raw := make([][]byte, len(presets))
		for i := range presets {
			b := make([]byte, protocol.AradAdventurePresetSize)
			copy(b, presets[i][:])
			raw[i] = b
		}
		st.AradPresets = raw
		_ = saveAdventureClub(store, w.account, st)
		return []outboundPacket{
			{Name: "arad_adventure_presets_updated", Kind: 0, ID: protocol.NotiAradAdventurePresets, Payload: buildAradAdventurePresetsPayload(st)},
			{Name: "arad_preset_rename_ack", Kind: 1, ID: protocol.CmdAradAdventureMercRecruit, Payload: []byte{1}},
		}, map[string]any{"preset_idx": presetIdx, "name": strings.TrimSpace(name)}, nil

	case protocol.CmdAradAdventureAction1:
		summonType, derr := protocol.DecodeAradAdventureMercSummon(plaintext)
		if derr != nil || summonType > protocol.AradMercSummonGold10 {
			return []outboundPacket{
				{Name: "arad_merc_summon_refused", Kind: 1, ID: cmdID, Payload: adventureRefusal(protocol.AradMercSummonErrGeneric)},
			}, map[string]any{"reason": "invalid summon mode", "mode": summonType}, nil
		}
		if st.AradGrowCapsules >= aradMercGrowCapsuleBlockAt {
			return []outboundPacket{
				{Name: "arad_merc_summon_refused", Kind: 1, ID: cmdID, Payload: adventureRefusal(protocol.AradMercSummonErrGeneric)},
			}, map[string]any{"reason": "grow capsules near cap", "capsules": st.AradGrowCapsules}, nil
		}

		var (
			summonCount int
			goldCost    uint32
			itemNeed    uint32
			usedFree    bool
		)
		switch summonType {
		case protocol.AradMercSummonRuby1:
			summonCount = 1
			itemNeed = 1
		case protocol.AradMercSummonRuby10:
			summonCount = 11
			if !st.AradFirstFreeSummonUsed {
				usedFree = true
			} else {
				itemNeed = 10
			}
		case protocol.AradMercSummonGold10:
			summonCount = 11
			if st.AradWeeklyGoldSummonCount >= aradMercWeeklyGoldLimit {
				return []outboundPacket{
					{Name: "arad_merc_summon_refused", Kind: 1, ID: cmdID, Payload: adventureRefusal(protocol.AradMercSummonErrWeeklyLimit)},
				}, map[string]any{"reason": "weekly gold summon limit reached", "count": st.AradWeeklyGoldSummonCount}, nil
			}
			goldCost = aradMercGoldSummonCost
		}

		costPackets, applied, errCode, cerr := w.deductAradSummonCost(
			ctx, rawFrame, now, goldCost,
			[][]uint32{aradMercSummonTicketIDs, aradMercSummonRubyIDs},
			itemNeed,
		)
		if cerr != nil {
			return []outboundPacket{
				{Name: "arad_merc_summon_refused", Kind: 1, ID: cmdID, Payload: adventureRefusal(errCode)},
			}, map[string]any{"reason": cerr.Error(), "mode": summonType, "code": errCode}, nil
		}
		if !applied {
			plan := make([]outboundPacket, 0, len(costPackets)+3)
			plan = append(plan, costPackets...)
			plan = append(plan,
				outboundPacket{Name: "arad_adventure_regions_updated", Kind: 0, ID: protocol.NotiAradAdventureRegions, Payload: buildAradAdventureRegionsPayload(st)},
				outboundPacket{Name: "arad_adventure_merc_list_updated", Kind: 0, ID: protocol.NotiAradAdventureMercList, Payload: protocol.EncodeAradAdventureMercList(0, buildAradAdventureMercListRecords(st))},
				outboundPacket{Name: "arad_adventure_summon_info_updated", Kind: 0, ID: protocol.NotiAradAdventureSummonInfo, Payload: buildAradAdventureSummonInfoPayload(st)},
				outboundPacket{Name: "arad_merc_summon_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeAradAdventureMercSummonAck(nil)},
			)
			return plan, map[string]any{"mode": summonType, "replayed": true}, nil
		}

		st.AradTutorialDone = true
		if usedFree {
			st.AradFirstFreeSummonUsed = true
		}
		if summonType == protocol.AradMercSummonGold10 {
			st.AradWeeklyGoldSummonCount++
		}

		type mercKey struct {
			job  int8
			grow int8
		}
		ownedIdx := make(map[mercKey]int, len(st.AradMercs))
		for i, m := range st.AradMercs {
			ownedIdx[mercKey{job: m.Job, grow: m.GrowType}] = i
			if m.UID >= st.AradNextMercUID {
				st.AradNextMercUID = m.UID
			}
		}

		results := make([]protocol.AradMercSummonResult, 0, summonCount)
		for i := 0; i < summonCount; i++ {
			pick := aradMercPool[cryptoRandUint32(uint32(len(aradMercPool)))]
			grade := rollAradMercGrade(cryptoRandUint32)
			key := mercKey{job: pick.Job, grow: pick.GrowType}
			idx, exists := ownedIdx[key]
			if !exists {
				st.AradNextMercUID++
				uid := st.AradNextMercUID
				st.AradMercs = append(st.AradMercs, persistedAradMerc{
					UID:      uid,
					Job:      pick.Job,
					GrowType: pick.GrowType,
					Grade:    grade,
					Level:    1,
					Power:    aradMercGradeAntievil[grade],
				})
				ownedIdx[key] = len(st.AradMercs) - 1
				results = append(results, protocol.AradMercSummonResult{
					MercUID:     uid,
					Grade:       grade,
					Job:         uint32(uint8(pick.Job)),
					GrowType:    uint32(uint8(pick.GrowType)),
					IsDuplicate: false,
				})
			} else if grade > st.AradMercs[idx].Grade {
				st.AradMercs[idx].Grade = grade
				lvl := st.AradMercs[idx].Level
				if lvl == 0 {
					lvl = 1
				}
				st.AradMercs[idx].Power = aradMercGradeAntievil[grade] + (lvl-1)*aradAdvLevelAntievil
				results = append(results, protocol.AradMercSummonResult{
					MercUID:     st.AradMercs[idx].UID,
					Grade:       grade,
					Job:         uint32(uint8(pick.Job)),
					GrowType:    uint32(uint8(pick.GrowType)),
					IsDuplicate: false,
				})
			} else {
				capGain := aradMercDuplicateCapsules[grade]
				if st.AradGrowCapsules+capGain > aradMercGrowCapsuleCap {
					st.AradGrowCapsules = aradMercGrowCapsuleCap
				} else {
					st.AradGrowCapsules += capGain
				}
				results = append(results, protocol.AradMercSummonResult{
					MercUID:     st.AradMercs[idx].UID,
					Grade:       grade,
					Job:         uint32(uint8(pick.Job)),
					GrowType:    uint32(uint8(pick.GrowType)),
					IsDuplicate: true,
				})
			}
		}

		if err := saveAdventureClub(store, w.account, st); err != nil {
			return nil, nil, err
		}

		plan := make([]outboundPacket, 0, len(costPackets)+3)
		plan = append(plan, costPackets...)
		plan = append(plan,
			outboundPacket{Name: "arad_adventure_regions_updated", Kind: 0, ID: protocol.NotiAradAdventureRegions, Payload: buildAradAdventureRegionsPayload(st)},
			outboundPacket{Name: "arad_adventure_merc_list_updated", Kind: 0, ID: protocol.NotiAradAdventureMercList, Payload: protocol.EncodeAradAdventureMercList(0, buildAradAdventureMercListRecords(st))},
			outboundPacket{Name: "arad_adventure_summon_info_updated", Kind: 0, ID: protocol.NotiAradAdventureSummonInfo, Payload: buildAradAdventureSummonInfoPayload(st)},
			outboundPacket{Name: "arad_merc_summon_ack", Kind: 1, ID: cmdID, Payload: protocol.EncodeAradAdventureMercSummonAck(results)},
		)
		return plan, map[string]any{
			"mode":         summonType,
			"count":        len(results),
			"free":         usedFree,
			"gold_cost":    goldCost,
			"item_need":    itemNeed,
			"mercs_total":  len(st.AradMercs),
			"grow_capsule": st.AradGrowCapsules,
		}, nil

	case protocol.CmdAradAdventureModeToggle:
		reqSrv := protocol.DecodeAradAdventureCharQuery(plaintext)
		srv := reqSrv
		if srv == 0 {
			srv = aradAdventureServerID(w)
		}
		var eq *inventory.EquipmentCatalog
		if w.characters != nil {
			eq = w.characters.Equipment
		}
		return []outboundPacket{
			{Name: "arad_adventure_char_list_updated", Kind: 0, ID: protocol.NotiAradAdventureCharList, Payload: protocol.EncodeAradAdventureMercList(0, buildAradAdventureCharListRecords(ctx, store, w.account, srv, eq, st))},
			{Name: "arad_adventure_merc_list_updated", Kind: 0, ID: protocol.NotiAradAdventureMercList, Payload: protocol.EncodeAradAdventureMercList(0, buildAradAdventureMercListRecords(st))},
			{Name: "arad_adventure_action_ack", Kind: 1, ID: cmdID, Payload: []byte{1}},
		}, map[string]any{"server_id": srv}, nil

	case protocol.CmdAradAdventureAction2:
		serverID, charID, mercUID, count, derr := protocol.DecodeAradAdventureMercFeed(plaintext)
		fed := uint32(0)
		fedChar := false
		if derr == nil && count > 0 && st.AradGrowCapsules > 0 {
			if mercUID > 0 {
				for i := range st.AradMercs {
					if st.AradMercs[i].UID == mercUID {
						grade := st.AradMercs[i].Grade
						if grade >= uint32(len(aradMercGradeAntievil)) {
							grade = uint32(len(aradMercGradeAntievil) - 1)
						}
						newLv, newExp, used, gained := aradApplyGrowCapsules(
							grade,
							st.AradMercs[i].Level,
							st.AradMercs[i].Exp,
							count,
							st.AradGrowCapsules,
						)
						if used > 0 {
							st.AradGrowCapsules -= used
							st.AradMercs[i].Level = newLv
							st.AradMercs[i].Exp = newExp
							if st.AradMercs[i].Power == 0 {
								st.AradMercs[i].Power = aradMercGradeAntievil[grade]
							}
							st.AradMercs[i].Power += gained * aradAdvLevelAntievil
							fed = used
							_ = saveAdventureClub(store, w.account, st)
						}
						break
					}
				}
			} else if charID > 0 && store != nil {
				chars, cerr := store.Characters(ctx, w.account)
				if cerr == nil {
					for _, ch := range chars {
						if uint32(ch.ID) != charID {
							continue
						}
						var cs character.State
						_ = json.Unmarshal(ch.State, &cs)
						curLv := aradClampLevel(uint32(cs.Level))
						if st.AradCharOverrides == nil {
							st.AradCharOverrides = map[uint32]persistedAradCharOverride{}
						}
						ov := st.AradCharOverrides[charID]
						if ovLv := aradClampLevel(ov.Level); ov.Level > 0 && ovLv > curLv {
							curLv = ovLv
						}
						newLv, newExp, used, gained := aradApplyGrowCapsules(
							aradAdvGradeAdventure,
							curLv,
							ov.Exp,
							count,
							st.AradGrowCapsules,
						)
						if used > 0 {
							st.AradGrowCapsules -= used
							ov.Level = newLv
							ov.Exp = newExp
							ov.BonusPower += gained * aradAdvLevelAntievil
							st.AradCharOverrides[charID] = ov
							fed = used
							fedChar = true
							_ = saveAdventureClub(store, w.account, st)
						}
						break
					}
				}
			}
		}
		if fed > 0 && fedChar {
			srv := serverID
			if srv == 0 {
				srv = aradAdventureServerID(w)
			}
			var eq *inventory.EquipmentCatalog
			if w.characters != nil {
				eq = w.characters.Equipment
			}
			return []outboundPacket{
				{Name: "arad_adventure_char_list_updated", Kind: 0, ID: protocol.NotiAradAdventureCharList, Payload: protocol.EncodeAradAdventureMercList(0, buildAradAdventureCharListRecords(ctx, store, w.account, srv, eq, st))},
				{Name: "arad_adventure_summon_info_updated", Kind: 0, ID: protocol.NotiAradAdventureSummonInfo, Payload: buildAradAdventureSummonInfoPayload(st)},
				{Name: "arad_adventure_action_ack", Kind: 1, ID: cmdID, Payload: []byte{1}},
			}, map[string]any{"char_id": charID, "capsules_used": fed}, nil
		}
		if fed > 0 {
			return []outboundPacket{
				{Name: "arad_adventure_merc_list_updated", Kind: 0, ID: protocol.NotiAradAdventureMercList, Payload: protocol.EncodeAradAdventureMercList(0, buildAradAdventureMercListRecords(st))},
				{Name: "arad_adventure_summon_info_updated", Kind: 0, ID: protocol.NotiAradAdventureSummonInfo, Payload: buildAradAdventureSummonInfoPayload(st)},
				{Name: "arad_adventure_action_ack", Kind: 1, ID: cmdID, Payload: []byte{1}},
			}, map[string]any{"merc_uid": mercUID, "capsules_used": fed}, nil
		}
		return []outboundPacket{
			{Name: "arad_adventure_action_refused", Kind: 1, ID: cmdID, Payload: adventureRefusal(3)},
		}, map[string]any{"bytes": len(plaintext), "reason": "no capsules fed"}, nil

	case protocol.CmdAradAdventureRewardClaim:
		var (
			oldCoins, newCoins uint32
			granted            uint32
		)
		curDay := adventureDayKey(now)
		if st.AradDailyRewardDayKey != curDay && aradAdventureRewardClaimOnce(ctx, store, w.role, cmdID, rawFrame) {
			oldCoins, newCoins = grantAdventureCoins(&st, adventureChallengeCoinBonus)
			granted = newCoins - oldCoins
			st.AradDailyRewardDayKey = curDay
			if err := saveAdventureClub(store, w.account, st); err != nil {
				return nil, nil, err
			}
		}
		overview := buildAdventureOverviewPayload(store, w.account, w.role.WireID, aradAdventureServerID(w), st, collection, now)
		srv := aradAdventureServerID(w)
		var eq *inventory.EquipmentCatalog
		if w.characters != nil {
			eq = w.characters.Equipment
		}
		plan := make([]outboundPacket, 0, 9)
		if newCoins > oldCoins {
			plan = append(plan, outboundPacket{
				Name:    "adventure_coin_toast",
				Kind:    0,
				ID:      protocol.NotiAdventureShopToast,
				Payload: protocol.AdventureShopToast(oldCoins, newCoins, adventureCoinShopIdx),
			})
		}
		plan = append(plan,
			outboundPacket{Name: "arad_adventure_regions_updated", Kind: 0, ID: protocol.NotiAradAdventureRegions, Payload: buildAradAdventureRegionsPayload(st)},
			outboundPacket{Name: "arad_adventure_board_updated", Kind: 0, ID: protocol.NotiAradAdventureBoard, Payload: protocol.EncodeAradAdventureBoard(activeConquerTab(st), st.AradTabs)},
			outboundPacket{Name: "arad_adventure_summon_info_updated", Kind: 0, ID: protocol.NotiAradAdventureSummonInfo, Payload: buildAradAdventureSummonInfoPayload(st)},
			outboundPacket{Name: "arad_adventure_abilities_updated", Kind: 0, ID: protocol.NotiAradAdventureAbilities, Payload: buildAradAdventureAbilitiesPayload(st)},
			outboundPacket{Name: "arad_adventure_presets_updated", Kind: 0, ID: protocol.NotiAradAdventurePresets, Payload: buildAradAdventurePresetsPayload(st)},
			outboundPacket{Name: "arad_adventure_char_list_updated", Kind: 0, ID: protocol.NotiAradAdventureCharList, Payload: protocol.EncodeAradAdventureMercList(0, buildAradAdventureCharListRecords(ctx, store, w.account, srv, eq, st))},
			outboundPacket{Name: "adventure_overview_updated", Kind: 0, ID: protocol.NotiAdventureOverview, Payload: protocol.AdventureOverviewBody(overview)},
			outboundPacket{Name: "arad_reward_claim_ack", Kind: 1, ID: protocol.CmdAradAdventureRewardClaim, Payload: protocol.AradAdventureRewardClaimAck(granted)},
		)
		return plan, map[string]any{"coins": st.AdventureCoins, "granted": granted}, nil

	case protocol.CmdAradAdventureTutorial:
		st.AradTutorialDone = true
		if err := saveAdventureClub(store, w.account, st); err != nil {
			return nil, nil, err
		}
		return []outboundPacket{
			{Name: "arad_tutorial_noti", Kind: 0, ID: protocol.NotiAradAdventureTutorial, Payload: protocol.AradAdventureTutorialNoti(1, 1)},
			{Name: "arad_notice_noti", Kind: 0, ID: protocol.NotiAradAdventureNotice, Payload: protocol.AradAdventureNoticeNoti(0)},
			{Name: "arad_adventure_summon_info_updated", Kind: 0, ID: protocol.NotiAradAdventureSummonInfo, Payload: buildAradAdventureSummonInfoPayload(st)},
		}, map[string]any{"tutorial_done": true}, nil

	case protocol.CmdAradAdventureSync:
		srv := aradAdventureServerID(w)
		var eq *inventory.EquipmentCatalog
		if w.characters != nil {
			eq = w.characters.Equipment
		}
		return []outboundPacket{
			{Name: "arad_adventure_sync_ack", Kind: 1, ID: protocol.CmdAradAdventureSync, Payload: []byte{1}},
			{Name: "arad_adventure_regions_sync", Kind: 0, ID: protocol.NotiAradAdventureRegions, Payload: buildAradAdventureRegionsPayload(st)},
			{Name: "arad_adventure_board_sync", Kind: 0, ID: protocol.NotiAradAdventureBoard, Payload: protocol.EncodeAradAdventureBoard(activeConquerTab(st), st.AradTabs)},
			{Name: "arad_adventure_mercs_sync", Kind: 0, ID: protocol.NotiAradAdventureMercs, Payload: protocol.EncodeAradAdventureMercs(buildAradAdventureMercEntries(st, collection))},
			{Name: "arad_adventure_merc_list_sync", Kind: 0, ID: protocol.NotiAradAdventureMercList, Payload: protocol.EncodeAradAdventureMercList(0, buildAradAdventureMercListRecords(st))},
			{Name: "arad_adventure_summon_info_sync", Kind: 0, ID: protocol.NotiAradAdventureSummonInfo, Payload: buildAradAdventureSummonInfoPayload(st)},
			{Name: "arad_adventure_abilities_sync", Kind: 0, ID: protocol.NotiAradAdventureAbilities, Payload: buildAradAdventureAbilitiesPayload(st)},
			{Name: "arad_adventure_presets_sync", Kind: 0, ID: protocol.NotiAradAdventurePresets, Payload: buildAradAdventurePresetsPayload(st)},
			{Name: "arad_adventure_char_list_sync", Kind: 0, ID: protocol.NotiAradAdventureCharList, Payload: protocol.EncodeAradAdventureMercList(0, buildAradAdventureCharListRecords(ctx, store, w.account, srv, eq, st))},
		}, map[string]any{}, nil

	case protocol.CmdAdventureExpeditionSet:
		// ACK 1452 (0x142856970) reads status + 4 body bytes.
		return []outboundPacket{
			{Name: "adventure_expedition_set_ack", Kind: 1, ID: protocol.CmdAdventureExpeditionSet, Payload: []byte{1, 0, 0, 0, 0}},
		}, map[string]any{"bytes": len(plaintext)}, nil

	case protocol.CmdAdventureExpeditionRun:
		var (
			oldCoins, newCoins uint32
			granted            uint32
		)
		curDay := adventureDayKey(now)
		if st.LegacyExpedClaimDayKey != curDay && aradAdventureRewardClaimOnce(ctx, store, w.role, cmdID, rawFrame) {
			st.AradTotalRuns++
			oldCoins, newCoins = grantAdventureCoins(&st, aradAdventureExpedCoins)
			granted = newCoins - oldCoins
			st.LegacyExpedClaimDayKey = curDay
			if err := saveAdventureClub(store, w.account, st); err != nil {
				return nil, nil, err
			}
		}
		overview := buildAdventureOverviewPayload(store, w.account, w.role.WireID, aradAdventureServerID(w), st, collection, now)
		plan := make([]outboundPacket, 0, 3)
		if newCoins > oldCoins {
			plan = append(plan, outboundPacket{
				Name:    "adventure_coin_toast",
				Kind:    0,
				ID:      protocol.NotiAdventureShopToast,
				Payload: protocol.AdventureShopToast(oldCoins, newCoins, adventureCoinShopIdx),
			})
		}
		plan = append(plan,
			outboundPacket{Name: "adventure_overview_updated", Kind: 0, ID: protocol.NotiAdventureOverview, Payload: protocol.AdventureOverviewBody(overview)},
			outboundPacket{Name: "adventure_expedition_run_ack", Kind: 1, ID: protocol.CmdAdventureExpeditionRun, Payload: protocol.AdventureExpeditionRunAck(granted)},
		)
		return plan, map[string]any{"bytes": len(plaintext), "coins": st.AdventureCoins, "granted": granted}, nil

	case protocol.CmdAdventureExpeditionAct:
		return []outboundPacket{
			{Name: "adventure_expedition_act_ack", Kind: 1, ID: protocol.CmdAdventureExpeditionAct, Payload: []byte{1}},
		}, map[string]any{"bytes": len(plaintext)}, nil

	case protocol.CmdAdventureExpeditionEnd:
		return []outboundPacket{
			{Name: "adventure_expedition_end_ack", Kind: 1, ID: protocol.CmdAdventureExpeditionEnd, Payload: []byte{1}},
		}, map[string]any{"bytes": len(plaintext)}, nil

	case protocol.CmdAdventureExpeditionSync:
		// 1700 (0x1428546c8 -> 0x142857d90) is registered as NOTI (Kind 0, 1 byte).
		return []outboundPacket{
			{Name: "adventure_expedition_sync_noti", Kind: 0, ID: protocol.CmdAdventureExpeditionSync, Payload: protocol.AdventureExpeditionSyncNoti(1)},
		}, map[string]any{"bytes": len(plaintext)}, nil
	}
	return nil, nil, nil
}

// onAdventureDungeonClear wraps onAdventureDungeonClearForRun for callers that
// do not pass an explicit dungeon ID or optimality flag.
func (w *worldSession) onAdventureDungeonClear(ctx context.Context, clearExp uint64, now time.Time) []outboundPacket {
	return w.onAdventureDungeonClearForRun(ctx, 0, clearExp, true, now)
}

func (w *worldSession) onAdventureDungeonClearForRun(ctx context.Context, dungeonID uint32, clearExp uint64, optimal bool, now time.Time) []outboundPacket {
	if w == nil || w.characters == nil || w.role.ID == 0 {
		return nil
	}
	store := w.characters.Store
	st, collection, err := loadAdventureClub(ctx, store, w.account, now)
	if err != nil {
		return nil
	}

	prevClubLevel := st.ClubLevel
	if clearExp > 0 {
		clubGain := uint64(float64(clearExp) * adventureExpRate)
		if clubGain < 1_000_000 {
			clubGain = 1_000_000
		}
		st.ClubLevel, st.ClubExp = addAdventureClubExp(st.ClubLevel, st.ClubExp, clubGain)
	}
	// Tab 1 Content Mastery 0: Recommended Dungeon Clears (optimal-level or Lv.100 only).
	if optimal || w.level >= 100 {
		st.ContentMastery[0]++
	}
	// Tab 1 Content Mastery 2..5: Raid clears.
	if raidIdx, ok := raidMasteryIndexFor(dungeonID); ok {
		st.ContentMastery[raidIdx]++
	}
	// Tab 7 Weekly Dungeon Info: track real weekly dungeon clears per-account and per-character.
	if col, ok := weeklyDungeonColumnFor(dungeonID); ok {
		if st.WeeklyClears == nil {
			st.WeeklyClears = map[byte]uint32{}
		}
		st.WeeklyClears[col]++
		if st.WeeklyClearsByChar == nil {
			st.WeeklyClearsByChar = map[int64]map[byte]uint32{}
		}
		if st.WeeklyClearsByChar[w.role.ID] == nil {
			st.WeeklyClearsByChar[w.role.ID] = map[byte]uint32{}
		}
		st.WeeklyClearsByChar[w.role.ID][col]++
	} else if optimal || w.level >= 100 {
		if st.WeeklyClears == nil {
			st.WeeklyClears = map[byte]uint32{}
		}
		st.WeeklyClears[st.WeeklyDungeonCols[0]]++
	}

	var out []outboundPacket

	// Honor Crystal EXP accumulation (Shop 0: 15,000,000 EXP -> +1 crystal, cap 250).
	if optimal || w.level >= 100 {
		crystalExpGain := clearExp
		if crystalExpGain < 1_500_000 {
			crystalExpGain = 1_500_000
		}
		oldCrystals := st.HonorCrystals
		if st.HonorCrystals < adventureHonorCrystalMaxPoints {
			total := uint64(st.HonorCrystalExp) + crystalExpGain
			earned := total / uint64(adventureHonorCrystalExpUnit)
			rem := total % uint64(adventureHonorCrystalExpUnit)
			if uint64(st.HonorCrystals)+earned >= uint64(adventureHonorCrystalMaxPoints) {
				st.HonorCrystals = adventureHonorCrystalMaxPoints
				st.HonorCrystalExp = 0
			} else {
				st.HonorCrystals += uint32(earned)
				st.HonorCrystalExp = uint32(rem)
			}
		}
		if st.HonorCrystals > oldCrystals {
			out = append(out, outboundPacket{
				Name:    "adventure_honor_crystal_toast",
				Kind:    0,
				ID:      protocol.NotiAdventureShopToast,
				Payload: protocol.AdventureShopToast(oldCrystals, st.HonorCrystals, adventureHonorCrystalShopIdx),
			})
		}
	}

	// Adventure Coin reward per optimal clear (Shop 3: +20 coins, cap 10,000).
	if optimal || w.level >= 100 {
		oldCoins, newCoins := grantAdventureCoins(&st, adventureCoinPerDungeonClear)
		if newCoins > oldCoins {
			out = append(out, outboundPacket{
				Name:    "adventure_coin_toast",
				Kind:    0,
				ID:      protocol.NotiAdventureShopToast,
				Payload: protocol.AdventureShopToast(oldCoins, newCoins, adventureCoinShopIdx),
			})
		}
	}

	// Growth Capsule & Character Proficiency EXP accumulation on Lv.100 characters.
	if w.level >= 100 {
		capGain := clearExp
		if capGain < 2_000_000 {
			capGain = 2_000_000
		}
		maxCapExp := adventureCapsuleExpPerUnit * adventureCapsuleMaxCount
		if st.GrowthCapsuleExp+capGain > maxCapExp {
			st.GrowthCapsuleExp = maxCapExp
		} else {
			st.GrowthCapsuleExp += capGain
		}
		// Persist Lv.100 character Proficiency EXP for Tab 4 Expertise badges.
		var cs character.State
		if json.Unmarshal(w.role.State, &cs) == nil {
			profGain := clearExp
			if profGain < 1_000_000 {
				profGain = 1_000_000
			}
			nextProf := cs.ProficiencyExp + profGain
			if rawState, merr := mergeRawStateFields(w.role.State, map[string]any{"proficiency_exp": nextProf}); merr == nil {
				evKey := fmt.Sprintf("proficiency:%d:%d:%d", w.role.ID, dungeonID, now.UnixNano())
				if saved, _, serr := store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, evKey, "adventure_proficiency", func(_ storage.Character) (json.RawMessage, json.RawMessage, error) {
					return rawState, json.RawMessage(`{}`), nil
				}); serr == nil {
					saved.WireID = w.role.WireID
					w.role = saved
					collection, _ = buildAdventureCollection(ctx, store, w.account)
				}
			}
		}
	}

	if err := saveAdventureClub(store, w.account, st); err != nil {
		return nil
	}

	overview := buildAdventureOverviewPayload(store, w.account, w.role.WireID, aradAdventureServerID(w), st, collection, now)
	out = append(out,
		outboundPacket{
			Name: "adventure_level_exp_updated",
			Kind: 0,
			ID:   protocol.NotiAdventureLevelExp,
			Payload: protocol.AdventureLevelExpUpdate(
				w.role.WireID, st.ClubLevel, st.ClubExp, adventureNextLevelExp(st.ClubLevel),
				st.GrowthCapsuleExp, st.GrowthCapsuleClaimed, [4]byte{},
			),
		},
		outboundPacket{
			Name:    "adventure_achievements_updated",
			Kind:    0,
			ID:      protocol.NotiAdventureAchievements,
			Payload: protocol.EncodeAdventureAchievements(w.explorerAchievementSnapshot(ctx, st.MainChallengeID)),
		},
		outboundPacket{
			Name:    "adventure_overview_updated",
			Kind:    0,
			ID:      protocol.NotiAdventureOverview,
			Payload: protocol.AdventureOverviewBody(overview),
		},
	)
	if st.ClubLevel > prevClubLevel {
		out = append(out, statusRecalcPacket("adventure_levelup_status_recalculated"))
	}
	return out
}
