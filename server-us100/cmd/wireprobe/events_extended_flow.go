package main

import (
	"context"
	"crypto/rand"
	"dfolan/internal/catalog"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"time"
)

type extendedEventState struct {
	// Event 320: Assault Ready Daily Gift
	Ev320LastDay string `json:"ev320_last_day,omitempty"`
	Ev320Claimed bool   `json:"ev320_claimed,omitempty"`

	// Event 511: 16th Anniversary Music Festival
	Ev511LastDay      string `json:"ev511_last_day,omitempty"`
	Ev511WeekKey      string `json:"ev511_week_key,omitempty"`
	Ev511Progress     int16  `json:"ev511_progress,omitempty"`
	Ev511BuffID       int16  `json:"ev511_buff_id,omitempty"`
	Ev511UsedBuffMask uint32 `json:"ev511_used_buff_mask,omitempty"`
	Ev511EncoreUsed   bool   `json:"ev511_encore_used,omitempty"`
	Ev511BuffUseCount int16  `json:"ev511_buff_use_count,omitempty"`
	Ev511FlyerDropSeq uint32 `json:"ev511_flyer_drop_seq,omitempty"`
	Ev511Score        int16  `json:"ev511_score,omitempty"` // legacy migration only
	Ev511Gauge        uint32 `json:"ev511_gauge,omitempty"` // legacy migration only
	Ev511RewardMask   uint32 `json:"ev511_reward_mask,omitempty"`

	// Event 514: Valentine & White Day (Sweet Machine)
	Ev514LastDay     string `json:"ev514_last_day,omitempty"`
	Ev514DailyDraws  uint16 `json:"ev514_daily_draws,omitempty"`
	Ev514DailyEarned byte   `json:"ev514_daily_earned,omitempty"`
	Ev514Points      uint16 `json:"ev514_points,omitempty"`
	Ev514DungeonProg byte   `json:"ev514_dungeon_prog,omitempty"`
	Ev514AccumMask   uint8  `json:"ev514_accum_mask,omitempty"`
	Ev514DrawSeq     uint32 `json:"ev514_draw_seq,omitempty"`

	// Event 518: Himan Stella New Song Growth Roadmap
	Ev518Purchased [32]uint32 `json:"ev518_purchased,omitempty"`
	Ev518DropSeq   uint32     `json:"ev518_drop_seq,omitempty"`

	// Event 519: Present for Mintai
	Ev519Progress      [9]uint32 `json:"ev519_progress,omitempty"`
	Ev519Made          [9]uint32 `json:"ev519_made,omitempty"`
	Ev519MilestoneMask [9]uint8  `json:"ev519_milestone_mask,omitempty"`
	Ev519MatDropSeq    uint32    `json:"ev519_mat_drop_seq,omitempty"`

	// Event 599: Attendance War
	Ev599LastDay        string `json:"ev599_last_day,omitempty"`
	Ev599OnlineSec      uint32 `json:"ev599_online_sec,omitempty"`
	Ev599ClaimedDaily   bool   `json:"ev599_claimed_daily,omitempty"`
	Ev599ClaimedWeekday bool   `json:"ev599_claimed_weekday,omitempty"`

	// Event 615: Danjin's Wandering Jar Shop
	Ev615LastDay       string    `json:"ev615_last_day,omitempty"`
	Ev615TotalDraws    uint32    `json:"ev615_total_draws,omitempty"`
	Ev615DrawSeq       uint32    `json:"ev615_draw_seq,omitempty"`
	Ev615JarDrawnMask  [4]uint32 `json:"ev615_jar_drawn_mask,omitempty"`
	Ev615FreeUsed      bool      `json:"ev615_free_used,omitempty"`
	Ev615MilestoneMask uint32    `json:"ev615_milestone_mask,omitempty"`

	// Event 616: Epic Drop Buff (companion to Event 615 Elixirs 50061241..50061245)
	Ev616Counts     [6]uint16 `json:"ev616_counts,omitempty"`
	Ev616ActiveBuff uint8     `json:"ev616_active_buff,omitempty"`
	Ev616PartSet    uint32    `json:"ev616_part_set,omitempty"`

	// Event 878: 17th Birthday Special Mission
	Ev878Progress [20]uint32 `json:"ev878_progress,omitempty"`
	Ev878Claimed  [20]bool   `json:"ev878_claimed,omitempty"`

	// Event 852: Job Support Roadmap
	Ev852Purchased [32]uint32 `json:"ev852_purchased,omitempty"`

	// Event 516: New Arad Pass
	Ev516XP                 uint32    `json:"ev516_xp,omitempty"`
	Ev516TierSet            bool      `json:"ev516_tier_set,omitempty"`
	Ev516Tier               uint8     `json:"ev516_tier,omitempty"` // 0=Free, 1=Plus, 2=Royal
	Ev516RoyalSelector      uint32    `json:"ev516_royal_selector,omitempty"`
	Ev516RoyalSelected      bool      `json:"ev516_royal_selected,omitempty"`
	Ev516RoyalChanged       bool      `json:"ev516_royal_changed,omitempty"`
	Ev516DailyDay           string    `json:"ev516_daily_day,omitempty"`
	Ev516DailyClaimed       bool      `json:"ev516_daily_claimed,omitempty"`
	Ev516RentalClaimed      bool      `json:"ev516_rental_claimed,omitempty"`
	Ev516RentalCount        uint8     `json:"ev516_rental_count,omitempty"` // 0=unclaimed, 1=initial claimed (1 repeat left), 2=exhausted
	Ev516FreeMask           uint64    `json:"ev516_free_mask,omitempty"`
	Ev516PlusMask           uint64    `json:"ev516_plus_mask,omitempty"`
	Ev516RoyalMask          uint64    `json:"ev516_royal_mask,omitempty"`
	Ev516MissionCounts      [8]uint16 `json:"ev516_mission_counts,omitempty"`
	Ev516RoyalMissionCounts [4]uint16 `json:"ev516_royal_mission_counts,omitempty"`

	// Event 802: New Character / Blitz Pass
	Ev802XP           uint32     `json:"ev802_xp,omitempty"`
	Ev802PaidSet      bool       `json:"ev802_paid_set,omitempty"`
	Ev802PaidUnlock   bool       `json:"ev802_paid_unlock,omitempty"`
	Ev802SelectedNode uint32     `json:"ev802_selected_node,omitempty"`
	Ev802RoleSelected bool       `json:"ev802_role_selected,omitempty"`
	Ev802FreeMask     uint64     `json:"ev802_free_mask,omitempty"`
	Ev802PaidMask     uint64     `json:"ev802_paid_mask,omitempty"`
	Ev802DailyCounts  [3]uint16  `json:"ev802_daily_counts,omitempty"`
	Ev802WeeklyCounts [5]uint16  `json:"ev802_weekly_counts,omitempty"`
	Ev802SeasonCounts [10]uint16 `json:"ev802_season_counts,omitempty"`
	Ev802DailyClaim   [3]bool    `json:"ev802_daily_claim,omitempty"`
	Ev802WeeklyClaim  [5]bool    `json:"ev802_weekly_claim,omitempty"`
	Ev802LastDay      string     `json:"ev802_last_day,omitempty"`
	Ev802WeekKey      string     `json:"ev802_week_key,omitempty"`

	// Event 620: Dalbi Weekly Attendance
	Ev620WeekKey        string `json:"ev620_week_key,omitempty"`
	Ev620OnlineSec      uint32 `json:"ev620_online_sec,omitempty"`
	Ev620ClaimedWeeks   byte   `json:"ev620_claimed_weeks,omitempty"`
	Ev620ClaimedMask    byte   `json:"ev620_claimed_mask,omitempty"`
	Ev620ClaimedWeekKey string `json:"ev620_claimed_week_key,omitempty"`

	// Event 502: Newbie Party / Always Welcome! Season 5 (NewbiePartyEventScript.evt)
	Ev502WeekKey        string `json:"ev502_week_key,omitempty"`
	Ev502LastLoginDay   string `json:"ev502_last_login_day,omitempty"`
	Ev502Coin0          uint32 `json:"ev502_coin0,omitempty"`          // 50009127 萌芽嫩芽 (cap 300/week)
	Ev502Coin1          uint32 `json:"ev502_coin1,omitempty"`          // 50009126 热情问候 (cap 300/week)
	Ev502LoginDays      uint32 `json:"ev502_login_days,omitempty"`     // weekly login mission (target 3)
	Ev502DungeonClears  uint32 `json:"ev502_dungeon_clears,omitempty"` // weekly proper dungeon mission (target 30)
	Ev502LoginClaimed   bool   `json:"ev502_login_claimed,omitempty"`
	Ev502DungeonClaimed bool   `json:"ev502_dungeon_claimed,omitempty"`
	Ev502DropSeq        uint32 `json:"ev502_drop_seq,omitempty"`
}

type ev615JarEntry struct {
	Template uint32
	Count    uint32
	Weight   uint32
}

type ev518NodeSpec struct {
	Limit  int
	Price  uint32
	Prev   []int
	Reward eventRewardItem
}

type ev519TierReward struct {
	Threshold uint32
	Reward    eventRewardItem
}

const (
	ev599DailyTargetSec    uint32 = 1800
	ev599WeekdayTargetSec  uint32 = 3600
	ev620WeeklyTargetSec   uint32 = 7200
	ev511FlyerItem         uint32 = 50061837
	ev511TicketItem        uint32 = 50061818
	ev511EncoreFlyerCost   uint32 = 4
	ev511MaxProgress       int16  = 20
	ev511Tier2Threshold    int16  = 15
	ev511CooldownMaxUses   int16  = 30
	ev518CoinItem          uint32 = 10335315
	ev519MaterialItem      uint32 = 50009379
	ev320GiftItem          uint32 = 590004319
	ev502WarmGreetingItem  uint32 = 50009127 // PVF name_50009127 = 萌芽嫩芽; kept identifier for compatibility
	ev502BuddingSproutItem uint32 = 50009126 // PVF name_50009126 = 热情问候; kept identifier for compatibility
	ev502WeeklyRewardItem  uint32 = 50009128
	ev502WeeklyCoinLimit   uint32 = 300
	ev502ClearCoinGrant    uint32 = 2
	ev502LoginTarget       uint32 = 3
	ev502DungeonTarget     uint32 = 30
)

// ev511VariousBuffBySlot maps Event 511 UI buff slots 1..14 to etc/variousbufflist.etc IDs (351..364).
var ev511VariousBuffBySlot = [15]uint32{
	0,
	351, 353, 355, 357, 359, 361, 363, // Lv1 (slots 1..7)
	352, 354, 356, 358, 360, 362, 364, // Lv2 (slots 8..14)
}

func ev511VariousBuffID(slot int16) uint32 {
	if slot < 1 || int(slot) >= len(ev511VariousBuffBySlot) {
		return 0
	}
	return ev511VariousBuffBySlot[slot]
}

func ev511NormalizeBuffSlot(raw int16) int16 {
	if raw >= 1 && raw <= 14 {
		return raw
	}
	if raw >= 351 && raw <= 364 {
		for slot := int16(1); slot <= 14; slot++ {
			if ev511VariousBuffBySlot[slot] == uint32(raw) {
				return slot
			}
		}
	}
	return 0
}

const (
	// Event 514 (ValentineAndWhiteDay.evt): 2 clears per draw, max 5 daily draws
	ev514DailyLimit    byte = 5
	ev514ClearsPerGift byte = 2
)

var (
	// Event 514 (ValentineAndWhiteDay.evt): 8 lottery rewards & 8 cumulative rewards (6 pts each)
	ev514LotteryPool  = []uint32{50062056, 50062057, 50062058, 50062059, 50062060, 50062061, 50062062, 50062063}
	ev514AccumRewards = []uint32{50062077, 50062078, 50062079, 50062080, 50062081, 50062082, 50062084, 50062083}

	// Event 518 (HimanStellaNewSong.evt): exact 32-node costs, limits, prerequisites, and rewards
	ev518NodeSpecs = [32]ev518NodeSpec{
		{Limit: 1, Price: 80, Prev: nil, Reward: eventRewardItem{10335742, 1}},
		{Limit: 1, Price: 15, Prev: []int{0}, Reward: eventRewardItem{10335301, 1}},
		{Limit: 1, Price: 100, Prev: []int{0}, Reward: eventRewardItem{10335312, 1}},
		{Limit: 1, Price: 20, Prev: []int{0}, Reward: eventRewardItem{10335308, 30}},
		{Limit: 1, Price: 50, Prev: []int{1}, Reward: eventRewardItem{10335326, 1}},
		{Limit: 1, Price: 75, Prev: []int{2}, Reward: eventRewardItem{10335311, 1}},
		{Limit: 1, Price: 250, Prev: []int{3}, Reward: eventRewardItem{10335302, 1}},
		{Limit: 1, Price: 700, Prev: []int{4}, Reward: eventRewardItem{10335303, 1}},
		{Limit: 1, Price: 25, Prev: []int{5}, Reward: eventRewardItem{10335310, 10}},
		{Limit: 1, Price: 200, Prev: []int{6}, Reward: eventRewardItem{10335320, 1}},
		{Limit: 1, Price: 500, Prev: []int{7}, Reward: eventRewardItem{10335322, 1}},
		{Limit: 1, Price: 700, Prev: []int{8}, Reward: eventRewardItem{10335303, 1}},
		{Limit: 1, Price: 400, Prev: []int{9}, Reward: eventRewardItem{10335319, 3}},
		{Limit: 1, Price: 1200, Prev: []int{11}, Reward: eventRewardItem{10335321, 1}},
		{Limit: 1, Price: 50, Prev: []int{13}, Reward: eventRewardItem{10335309, 5}},
		{Limit: 1, Price: 250, Prev: []int{13}, Reward: eventRewardItem{10335307, 1}},
		{Limit: 1, Price: 50, Prev: []int{13}, Reward: eventRewardItem{10335309, 5}},
		{Limit: 1, Price: 700, Prev: []int{14}, Reward: eventRewardItem{10335303, 1}},
		{Limit: 1, Price: 150, Prev: []int{15}, Reward: eventRewardItem{10335323, 1}},
		{Limit: 1, Price: 400, Prev: []int{16}, Reward: eventRewardItem{10335313, 1}},
		{Limit: 1, Price: 400, Prev: []int{17}, Reward: eventRewardItem{10335313, 1}},
		{Limit: 1, Price: 300, Prev: []int{18}, Reward: eventRewardItem{10335314, 1}},
		{Limit: 1, Price: 700, Prev: []int{19}, Reward: eventRewardItem{10335303, 1}},
		{Limit: 1, Price: 1200, Prev: []int{20}, Reward: eventRewardItem{10335304, 3}},
		{Limit: 1, Price: 800, Prev: []int{21}, Reward: eventRewardItem{10335305, 5}},
		{Limit: 1, Price: 1000, Prev: []int{22}, Reward: eventRewardItem{10335306, 1}},
		{Limit: 1, Price: 700, Prev: []int{24}, Reward: eventRewardItem{10335303, 1}},
		{Limit: 1, Price: 100, Prev: []int{26}, Reward: eventRewardItem{10335312, 1}},
		{Limit: 1, Price: 250, Prev: []int{26}, Reward: eventRewardItem{10335307, 1}},
		{Limit: 1, Price: 700, Prev: []int{27}, Reward: eventRewardItem{10335316, 1}},
		{Limit: 1, Price: 400, Prev: []int{28}, Reward: eventRewardItem{10335313, 1}},
		{Limit: -1, Price: 250, Prev: []int{29, 30}, Reward: eventRewardItem{10335318, 1}},
	}

	// Event 519 (PresentForMintai.evt): per-slot 45/90/150 tier rewards & slot 8 dreamcatcher
	ev519SlotTiers = [9][]ev519TierReward{
		{{45, eventRewardItem{50009380, 1}}, {90, eventRewardItem{50009381, 1}}, {150, eventRewardItem{50009382, 1}}},
		{{45, eventRewardItem{50009383, 1}}, {90, eventRewardItem{50009384, 1}}, {150, eventRewardItem{50009384, 1}}},
		{{45, eventRewardItem{50009382, 1}}, {90, eventRewardItem{50009381, 1}}, {150, eventRewardItem{50009385, 1}}},
		{{45, eventRewardItem{50009383, 1}}, {90, eventRewardItem{50009389, 1}}, {150, eventRewardItem{50009382, 1}}},
		{{45, eventRewardItem{50009383, 1}}, {90, eventRewardItem{50009387, 1}}, {150, eventRewardItem{50009388, 1}}},
		{{45, eventRewardItem{50009380, 1}}, {90, eventRewardItem{50009389, 1}}, {150, eventRewardItem{50009382, 1}}},
		{{45, eventRewardItem{50009383, 1}}, {90, eventRewardItem{50009383, 1}}, {150, eventRewardItem{50009388, 1}}},
		{{45, eventRewardItem{50009388, 1}}, {90, eventRewardItem{50009386, 1}}, {150, eventRewardItem{50009384, 1}}},
		{{100, eventRewardItem{50009447, 1}}},
	}

	// Event 599 (AttendanceWarEvent.evt):
	//   [daily reset time] = 6 (06:00 local rollover; matches DFO.exe 0x140422304)
	//   [need second for reward] = 1800 (daily 30m -> weekday chest), 3600 (extra 60m -> 10331880)
	//   [day of the week reward] weekday index 0=Sun..6=Sat -> 30m reward template
	//   [every day reward] -> 60m extra reward template
	ev599ExtraReward    = eventRewardItem{Template: 10331880, Count: 1}
	ev599WeekdayRewards = [7]uint32{10331884, 10331885, 10331886, 10331887, 10331881, 10331882, 10331883}

	// Event 615 (JarShopEvent.evt): coin + weighted pools (0..3) + draw count milestones (5/15/30/45/60)
	ev615CoinItem uint32 = 50061226
	ev615JarCosts        = [4]uint32{5, 4, 3, 5}
	ev615JarPools        = [4][]ev615JarEntry{
		// Jar 0: 阿琳的袖珍罐 (unlimited, 18 items, 5 coins or 1/day free)
		{
			{50061270, 1, 1000}, {50061234, 1, 900}, {50061269, 1, 800}, {50061269, 2, 800},
			{50061273, 1, 1000}, {50061274, 1, 900}, {50061252, 3, 700}, {50061275, 1, 500},
			{50061271, 1, 800}, {50061272, 1, 800}, {50061276, 1, 600}, {50061280, 1, 600},
			{50061277, 1, 250}, {50061278, 1, 150}, {50061259, 1, 40}, {50061279, 1, 100},
			{50061250, 1, 30}, {50061281, 1, 30},
		},
		// Jar 1: 曼锦的袖珍罐 (limited, 20 items, 4 coins)
		{
			{50061234, 1, 750}, {50061235, 1, 750}, {50061240, 1, 750}, {50061240, 2, 750},
			{50061236, 1, 750}, {50061237, 1, 750}, {50061241, 1, 750}, {50061242, 1, 750},
			{50061239, 1, 750}, {50061290, 1, 550}, {50061246, 1, 240}, {50061238, 1, 750},
			{50061247, 1, 220}, {50061248, 1, 200}, {50061249, 1, 140}, {50061291, 1, 250},
			{50061293, 1, 350}, {50061292, 1, 450}, {50061250, 1, 70}, {50061233, 1, 30},
		},
		// Jar 2: 波金的袖珍罐 (limited, 20 items, 3 coins)
		{
			{50061234, 1, 750}, {50061235, 1, 750}, {50061240, 1, 750}, {50061240, 2, 750},
			{50061236, 1, 750}, {50061237, 1, 750}, {50061243, 1, 750}, {50061244, 1, 750},
			{50061252, 5, 500}, {50061252, 10, 400}, {50061238, 1, 750}, {50061239, 1, 750},
			{50061255, 1, 350}, {50061256, 1, 150}, {50061253, 1, 400}, {50061254, 1, 300},
			{50061257, 1, 200}, {50061258, 1, 100}, {50061259, 1, 70}, {50061233, 1, 30},
		},
		// Jar 3: 前辈的袖珍罐 (limited, 20 items, 5 coins)
		{
			{50061234, 1, 800}, {50061235, 1, 750}, {50061240, 1, 750}, {50061240, 2, 750},
			{50061236, 1, 750}, {50061237, 1, 750}, {50061245, 1, 750}, {50061238, 1, 750},
			{50061239, 1, 750}, {50061261, 1, 750}, {50061263, 1, 550}, {50061265, 1, 450},
			{50061267, 1, 350}, {50061268, 1, 100}, {50061260, 1, 260}, {50061262, 1, 240},
			{50061264, 1, 210}, {50061266, 1, 190}, {50061251, 1, 70}, {50061233, 1, 30},
		},
	}
	ev615MilestoneCounts  = []uint32{5, 15, 30, 45, 60}
	ev615MilestoneRewards = []uint32{50061230, 50061229, 50061231, 50061232, 50061233}

	// Event 878 (Dnf17thBirthdayEvent.evt): 17 missions (0..16) -> goal count + reward
	ev878MissionGoals = [17]uint32{1, 1, 1, 1, 1, 17, 17, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1}
	ev878Rewards      = [17]eventRewardItem{
		{10336588, 1}, {10336569, 1}, {10336571, 1}, {10336579, 1},
		{10336580, 1}, {10336563, 1}, {10336564, 1}, {10336565, 1},
		{10336566, 1}, {10336574, 1}, {10336570, 1}, {10334959, 1},
		{10336578, 1}, {10336572, 1}, {10336572, 1}, {10336572, 1},
		{10336573, 1},
	}

	// Event 852 (JobSupportEvent.evt): nodes 0..27
	ev852NodeRewards = [28]eventRewardItem{
		{10326071, 1}, {10326070, 1}, {10326071, 1}, {10326070, 1},
		{10326068, 1}, {10326069, 1}, {10326068, 1}, {10326072, 1},
		{10326075, 1}, {10326073, 1}, {10326074, 1}, {10326071, 1},
		{10326074, 1}, {10326070, 1}, {10326069, 1}, {10326075, 1},
		{10326074, 1}, {10326071, 1}, {10326070, 1}, {10326075, 1},
		{10326076, 1}, {10326074, 1}, {10326068, 1}, {10326068, 1},
		{10326074, 1}, {10326074, 1}, {10326075, 1}, {10326077, 1},
	}

	// Event 620 (WeeklyTimeAttendanceEvent.evt): weekly playtime rewards 1..5
	ev620WeeklyRewards = []uint32{10326961, 10326974, 10326977, 10326980, 10326983}

	// Event 516 (NewAradPassEvent.evt): 50 levels & 3-track reward table
	ev516LevelXP = [50]uint32{
		0, 600, 1200, 1800, 2400, 3000, 3600, 4200, 4800, 5400,
		6200, 7000, 7800, 8600, 9400, 10200, 11000, 11800, 12600, 13400,
		14400, 15400, 16400, 17400, 18400, 19400, 20400, 21400, 22400, 23400,
		24600, 25800, 27000, 28200, 29400, 30600, 31800, 33000, 34200, 35400,
		36800, 38200, 39600, 41000, 42500, 44000, 45500, 47000, 48500, 50000,
	}
	ev516FreeRewards = [25]eventRewardItem{
		{10338217, 1}, {10338219, 1}, {10338223, 1}, {10338363, 1}, {10338228, 1},
		{10338219, 1}, {10338230, 1}, {10338363, 1}, {10338369, 2}, {10338220, 1},
		{10338234, 1}, {10338364, 1}, {10338238, 1}, {10338220, 1}, {10338228, 1},
		{10338366, 1}, {10338244, 1}, {10338221, 1}, {10338238, 1}, {10338366, 1},
		{10338247, 1}, {10338221, 1}, {10338234, 1}, {10338367, 1}, {10338324, 1},
	}
	ev516PlusRewards = [25]eventRewardItem{
		{10338218, 1}, {10338220, 1}, {10338224, 1}, {10338364, 1}, {10338229, 1},
		{10338220, 1}, {10338231, 1}, {10338364, 1}, {10338233, 1}, {10338369, 3},
		{10338235, 1}, {10338365, 1}, {10338239, 1}, {10338221, 1}, {10338240, 1},
		{10338367, 1}, {10338245, 1}, {10338222, 1}, {10338246, 1}, {10338367, 1},
		{10338248, 1}, {10338222, 1}, {10338235, 1}, {10338368, 1}, {10338320, 1},
	}
	ev516RoyalRewards = [5]eventRewardItem{
		{10338325, 3}, {10338249, 1}, {10338327, 1}, {10338326, 1}, {10338249, 1},
	}
	// Event 516 [royalpass first reward] (01-newaradpassevent.evt):
	// Growth Epic Set Box, Royal Title Box, Royal Rare Clone Avatar Box, Royal Creature Box.
	ev516RoyalRentalRewards = [4]eventRewardItem{
		{10318417, 1}, {10319254, 1}, {10318548, 1}, {10319255, 1},
	}

	// Event 802 (NewCharacterPassEvent.evt): 40 levels & 2 tracks (Free/Paid)
	ev802LevelXP = [40]uint32{
		0, 300, 600, 900, 1200, 1600, 2000, 2400, 2800, 3200,
		3600, 4000, 4400, 4800, 5200, 5700, 6200, 6700, 7200, 7700,
		8300, 8900, 9500, 10100, 10700, 11300, 11900, 12500, 13100, 13700,
		14400, 15100, 15800, 16500, 17200, 17900, 18600, 19300, 20000, 20700,
	}
	ev802FreeRewards = [40]uint32{
		590704064, 590704064, 590704064, 590704064, 590704065, 590704064, 590704064, 590704064, 590704064, 590704066,
		590704064, 590704064, 590704064, 590704064, 590704066, 590704064, 590704064, 590704064, 590704064, 590704067,
		590704064, 590704064, 590704064, 590704064, 590704067, 590704064, 590704064, 590704064, 590704064, 590704067,
		590704064, 590704064, 590704064, 590704064, 590704069, 590704064, 590704064, 590704064, 590704064, 590704070,
	}
	ev802PaidRewards = [40]uint32{
		590704071, 590704072, 590704073, 590704074, 590704075, 590704076, 590704073, 590704074, 590704077, 590704078,
		590704073, 590704074, 590704079, 590704073, 590704072, 590704077, 590704074, 590704075, 590704073, 590704082,
		590704080, 590704072, 590704073, 590704074, 590704075, 590704077, 590704072, 590704074, 590704078, 590704077,
		590704073, 590704074, 590704075, 590704076, 590704073, 590704074, 590704077, 590704072, 590704073, 590704081,
	}
)

func extendedActiveEventEntries(
	makeEntry func(id uint16, color byte, title, subtitle string, detailLines ...string) protocol.ActiveEventEntry,
) []protocol.ActiveEventEntry {
	// Keep NOTI 108 Title empty and all fallback strings ASCII-only because
	// US100 DFO.exe decodes NOTI 108 strings with CP437 (0x144e6eec0). Native
	// UTF-16LE Chinese titles, HUD tooltips, and calendar details live in
	// Script.pvf (informationbuttoninfo.evn, eventlistwindow.evt, XUI TitleString).
	birthday := makeEntry(
		protocol.EventIDDnf17thBirthday, 4,
		"", "Anniversary",
		"17th Birthday Special Mission",
		"Complete missions to claim celebration gifts.",
		"Status: Active on server",
	)
	birthday.Link = "Live/Event/Kor/2022/0804_ThingSSpecialMission/main.xui"

	return []protocol.ActiveEventEntry{
		makeEntry(uint16(protocol.EventIDAradPass), 3,
			"", "Arad Pass",
			"Arad Pass Season 11",
			"Complete missions to reach Lv.50.",
			"Status: Active on server",
		),
		makeEntry(uint16(protocol.EventIDNewCharacterPass), 3,
			"", "Blitz Pass",
			"Blitz Pass",
			"Complete pass missions to reach Lv.40.",
			"Status: Active on server",
		),
		makeEntry(protocol.EventIDMusicFestival, 4,
			"", "Music Festival",
			"Hendon Myre Music Festival",
			"Select daily buffs and build festival gauge.",
			"Status: Active on server",
		),
		makeEntry(protocol.EventIDValentineWhiteDay, 4,
			"", "Sweet Machine",
			"Sweet Surprise Candy Machine",
			"Draw daily gifts and spend points for rewards.",
			"Status: Active on server",
		),
		makeEntry(protocol.EventIDHimanStellaNewSong, 3,
			"", "Growth Roadmap",
			"Himan Stella's New Song",
			"Collect Natural Notes in dungeons for roadmap rewards.",
			"Status: Active on server",
		),
		makeEntry(protocol.EventIDPresentForMintai, 4,
			"", "Craft Gift",
			"Present for Mintai",
			"Gather Warm Hearts to craft gifts for Mintai.",
			"Status: Active on server",
		),
		makeEntry(protocol.EventIDAttendanceWar, 3,
			"", "Daily Playtime",
			"Attendance War",
			"Play 30m/60m daily to claim support chests.",
			"Status: Active on server",
		),
		makeEntry(protocol.EventIDJarShop, 4,
			"", "Jar Shop",
			"Danjin's Wandering Jar Shop",
			"Open free daily & coin jars for milestone gifts.",
			"Status: Active on server",
		),
		makeEntry(protocol.EventIDWeeklyTimeAttendance, 3,
			"", "Weekly Playtime",
			"Dalbi's Secret Closet",
			"Accumulate 2h weekly playtime for avatar rewards.",
			"Status: Active on server",
		),
		makeEntry(protocol.EventIDJobSupport, 2,
			"", "Job Support",
			"Job Support Roadmap",
			"Earn points to unlock 28 roadmap rewards.",
			"Status: Active on server",
		),
		birthday,
		makeEntry(protocol.EventIDDailyGift, 2,
			"", "Daily Supply",
			"Assault Ready Daily Gift",
			"Talk to AT-SO Walker in Seria's Room for daily gifts.",
			"Status: Active on server",
		),
		makeEntry(protocol.EventIDNewFriendHighFive, 2,
			"", "Welcome Event",
			"Newbie High-Five Festival",
			"Team up and clear dungeons for celebration rewards.",
			"Status: Active on server",
		),
		// Passive / companion list/event.lst activations without calendar clutter
		{EventID: protocol.EventIDThreeBuff, HasDetail: false},
		{EventID: protocol.EventIDEpicDropBuff, HasDetail: false},
		{EventID: protocol.EventIDPcRoomContractPremium, HasDetail: false},
		{EventID: protocol.EventIDNewbieMinInfo, HasDetail: false},
		{EventID: protocol.EventIDNewbieParty, HasDetail: false},
		{EventID: protocol.EventIDNewbieChat, HasDetail: false},
	}
}

func (w *worldSession) initExtendedEventState(st *persistedEventUIState, day, week string) {
	if st.Ext.Ev511Progress == 0 && st.Ext.Ev511Score > 0 {
		p := st.Ext.Ev511Score / 5
		if p < 1 {
			p = 1
		}
		if p > ev511MaxProgress {
			p = ev511MaxProgress
		}
		st.Ext.Ev511Progress = p
		st.Ext.Ev511Score = 0
		st.Ext.Ev511Gauge = 0
	}
	st.Ext.Ev511BuffID = ev511NormalizeBuffSlot(st.Ext.Ev511BuffID)
	if st.Ext.Ev511LastDay != day {
		st.Ext.Ev511LastDay = day
		st.Ext.Ev511BuffID = 0
		st.Ext.Ev511BuffUseCount = 0
	}
	if st.Ext.Ev511WeekKey != week {
		st.Ext.Ev511WeekKey = week
		st.Ext.Ev511UsedBuffMask = 0
		st.Ext.Ev511EncoreUsed = false
	}
	if st.Ext.Ev511BuffID > 0 {
		st.Ext.Ev511UsedBuffMask |= uint32(1) << uint(st.Ext.Ev511BuffID)
	}
	if st.Ext.Ev320LastDay != day {
		st.Ext.Ev320LastDay = day
		st.Ext.Ev320Claimed = false
	}
	if st.Ext.Ev516DailyDay != day {
		st.Ext.Ev516DailyDay = day
		st.Ext.Ev516DailyClaimed = false
	}
	if st.Ext.Ev514LastDay != day {
		st.Ext.Ev514LastDay = day
		st.Ext.Ev514DailyEarned = 0
		st.Ext.Ev514DungeonProg = 0
	}
	if st.Ext.Ev599LastDay != day {
		st.Ext.Ev599LastDay = day
		st.Ext.Ev599OnlineSec = 0
		st.Ext.Ev599ClaimedDaily = false
		st.Ext.Ev599ClaimedWeekday = false
	}
	if st.Ext.Ev615LastDay != day {
		st.Ext.Ev615LastDay = day
		st.Ext.Ev615FreeUsed = false
	}
	if st.Ext.Ev620WeekKey != week {
		st.Ext.Ev620WeekKey = week
		st.Ext.Ev620OnlineSec = 0
	}
	if st.Ext.Ev502WeekKey != week {
		st.Ext.Ev502WeekKey = week
		st.Ext.Ev502LastLoginDay = ""
		st.Ext.Ev502Coin0 = 0
		st.Ext.Ev502Coin1 = 0
		st.Ext.Ev502LoginDays = 0
		st.Ext.Ev502DungeonClears = 0
		st.Ext.Ev502LoginClaimed = false
		st.Ext.Ev502DungeonClaimed = false
	}
	if st.Ext.Ev502LastLoginDay != day {
		st.Ext.Ev502LastLoginDay = day
		if st.Ext.Ev502LoginDays < ev502LoginTarget {
			st.Ext.Ev502LoginDays++
		}
	}
	if st.Ext.Ev802LastDay != day {
		st.Ext.Ev802LastDay = day
		st.Ext.Ev802DailyCounts = [3]uint16{}
		st.Ext.Ev802DailyClaim = [3]bool{}
	}
	if st.Ext.Ev802WeekKey != week {
		st.Ext.Ev802WeekKey = week
		st.Ext.Ev802WeeklyCounts = [5]uint16{1, 0, 0, 0, 0}
		st.Ext.Ev802WeeklyClaim = [5]bool{}
	} else if st.Ext.Ev802WeeklyCounts[0] < 6 {
		// Attendance mission advances on distinct login days, initialized at >=1 today.
		if st.Ext.Ev802WeeklyCounts[0] == 0 {
			st.Ext.Ev802WeeklyCounts[0] = 1
		}
	}
	if w != nil && len(w.role.State) > 0 {
		var rs struct {
			Level       int  `json:"level"`
			Advancement byte `json:"advancement"`
		}
		if json.Unmarshal(w.role.State, &rs) == nil {
			if rs.Level >= 17 && st.Ext.Ev878Progress[1] == 0 {
				st.Ext.Ev878Progress[1] = 1
			}
			if rs.Level >= 30 && st.Ext.Ev802SeasonCounts[5] == 0 {
				st.Ext.Ev802SeasonCounts[5] = 1
			}
			if rs.Advancement > 0 && st.Ext.Ev802SeasonCounts[4] == 0 {
				st.Ext.Ev802SeasonCounts[4] = 1
			}
		}
	}
	if st.Ext.Ev802RoleSelected && st.Ext.Ev802SeasonCounts[0] == 0 {
		st.Ext.Ev802SeasonCounts[0] = 1
	}
}

func advanceExtendedOnlineTime(ext *extendedEventState, deltaSec uint32) (changed, crossed bool) {
	if ext.Ev599OnlineSec < ev599WeekdayTargetSec {
		before := ext.Ev599OnlineSec
		ext.Ev599OnlineSec += deltaSec
		if ext.Ev599OnlineSec > ev599WeekdayTargetSec {
			ext.Ev599OnlineSec = ev599WeekdayTargetSec
		}
		changed = true
		if (before < ev599DailyTargetSec && ext.Ev599OnlineSec >= ev599DailyTargetSec) ||
			(before < ev599WeekdayTargetSec && ext.Ev599OnlineSec >= ev599WeekdayTargetSec) {
			crossed = true
		}
	}
	if ext.Ev620OnlineSec < ev620WeeklyTargetSec {
		before := ext.Ev620OnlineSec
		ext.Ev620OnlineSec += deltaSec
		if ext.Ev620OnlineSec > ev620WeeklyTargetSec {
			ext.Ev620OnlineSec = ev620WeeklyTargetSec
		}
		changed = true
		if before < ev620WeeklyTargetSec && ext.Ev620OnlineSec >= ev620WeeklyTargetSec {
			crossed = true
		}
	}
	if ext.Ev878Progress[6] < 17 {
		addMin := deltaSec / 60
		if addMin > 0 {
			ext.Ev878Progress[6] += addMin
			if ext.Ev878Progress[6] > 17 {
				ext.Ev878Progress[6] = 17
			}
			changed = true
		}
	}
	return changed, crossed
}

func ev516Level(xp uint32) byte {
	lv := byte(1)
	for i := 1; i < len(ev516LevelXP); i++ {
		if xp >= ev516LevelXP[i] {
			lv = byte(i + 1)
		}
	}
	return lv
}

func ev802Level(xp uint32) uint16 {
	lv := uint16(1)
	for i := 1; i < len(ev802LevelXP); i++ {
		if xp >= ev802LevelXP[i] {
			lv = uint16(i + 1)
		}
	}
	return lv
}

func ev516EffectiveTier(ext extendedEventState) byte {
	if !ext.Ev516TierSet {
		return 2
	}
	if ext.Ev516Tier > 2 {
		return 2
	}
	return ext.Ev516Tier
}

func ev516EffectiveRentalCount(ext extendedEventState) uint8 {
	if ext.Ev516RentalCount > 0 {
		return ext.Ev516RentalCount
	}
	if ext.Ev516RentalClaimed {
		return 2
	}
	return 0
}

func ev802EffectivePaid(ext extendedEventState) bool {
	if !ext.Ev802PaidSet {
		return true
	}
	return ext.Ev802PaidUnlock
}

func passSyncSignature(ext extendedEventState) string {
	return fmt.Sprintf("%d:%d:%v:%d", ev516EffectiveTier(ext), ext.Ev516XP, ev802EffectivePaid(ext), ext.Ev802XP)
}

func ev516BuyableMileageXP(xp uint32) uint32 {
	if xp >= protocol.AradPassMaxXP {
		return 0
	}
	return ((protocol.AradPassMaxXP - xp + 99) / 100) * 100
}

func ev516StatusPacket(ext extendedEventState) outboundPacket {
	var s protocol.AradPassStatus
	s.Prefix[0] = ev516EffectiveTier(ext)
	_ = s.SetLevelProgress(ev516Level(ext.Ev516XP), ext.Ev516XP)
	normalIDs := [8]byte{1, 2, 17, 18, 19, 20, 3, 4}
	normalGoals := [8]uint16{4, 3, 3, 3, 1, 3, 3, 3}
	normalXPs := [8]uint32{300, 100, 50, 50, 50, 50, 100, 100}
	var weeklyGained uint32
	for i, id := range normalIDs {
		s.First[i][0] = id
		cnt := ext.Ev516MissionCounts[i]
		binary.LittleEndian.PutUint16(s.First[i][1:3], cnt)
		clears := cnt / normalGoals[i]
		accumXP := uint32(clears) * normalXPs[i]
		binary.LittleEndian.PutUint16(s.First[i][3:5], uint16(accumXP/10))
		binary.LittleEndian.PutUint16(s.First[i][5:7], clears)
		weeklyGained += accumXP
	}
	if weeklyGained > protocol.AradPassWeeklyGainableXP {
		weeklyGained = protocol.AradPassWeeklyGainableXP
	}
	s.SetWeeklyEXP(weeklyGained, protocol.AradPassWeeklyGainableXP)
	s.SetBuyableMileageEXP(ev516BuyableMileageXP(ext.Ev516XP))
	royalIDs := [4]byte{1, 3, 9, 10}
	royalGoals := [4]uint16{100, 100, 20, 20}
	royalXPs := [4]uint32{600, 600, 600, 600}
	for i, id := range royalIDs {
		s.Second[i][0] = id
		cnt := ext.Ev516RoyalMissionCounts[i]
		binary.LittleEndian.PutUint16(s.Second[i][1:3], cnt)
		clears := cnt / royalGoals[i]
		accumXP := uint32(clears) * royalXPs[i]
		binary.LittleEndian.PutUint16(s.Second[i][3:5], uint16(accumXP/10))
		binary.LittleEndian.PutUint16(s.Second[i][5:7], clears)
	}
	for slot := byte(1); slot <= 25; slot++ {
		if (ext.Ev516FreeMask & (uint64(1) << slot)) != 0 {
			_ = s.SetRewardClaimed(protocol.LegacyPassRewardSlot{Track: 0, Slot: slot}, true)
		}
		if (ext.Ev516PlusMask & (uint64(1) << slot)) != 0 {
			_ = s.SetRewardClaimed(protocol.LegacyPassRewardSlot{Track: 1, Slot: slot}, true)
		}
	}
	for slot := byte(1); slot <= 5; slot++ {
		if (ext.Ev516RoyalMask & (uint64(1) << slot)) != 0 {
			_ = s.SetRewardClaimed(protocol.LegacyPassRewardSlot{Track: 2, Slot: slot}, true)
		}
	}
	if ext.Ev516DailyClaimed {
		s.Trailer[0] = 1 // track=3 slot=1 (0xac0): hide DailyReward_Activate & show check_00
	}
	if ev516EffectiveTier(ext) >= 2 {
		switch ev516EffectiveRentalCount(ext) {
		case 0:
			s.Trailer[302] = 1 // 0xbee: remaining rental claim count (enabled)
			s.Trailer[303] = 1 // 0xbef: first-time receive ("接收" -> CMD 681 [516, 6])
		case 1:
			s.Trailer[302] = 1 // 0xbee: remaining repeat claim count (enabled)
			s.Trailer[303] = 0 // 0xbef: repeat receive ("重新接收 (1/1)" -> CMD 681 [516, 5])
		}
	}
	raw := s.Encode()
	return outboundPacket{"event_516_arad_pass_status", 0, protocol.NotiAradPassMain, raw[:]}
}

func ev516AuxPacket(ext extendedEventState) outboundPacket {
	sel := protocol.AradRoyalNoSelector
	if ext.Ev516RoyalSelected {
		sel = ext.Ev516RoyalSelector
	}
	callbacks := [2]byte{1, 1}
	if ext.Ev516RoyalSelected {
		callbacks[0] = 0
		if ext.Ev516RoyalChanged {
			callbacks[1] = 0
		}
	}
	a := protocol.AradPassAux{Callbacks: callbacks}
	raw := a.WithRoyalSelector(sel)
	return outboundPacket{"event_516_arad_pass_aux", 0, protocol.NotiAradPassExtra, raw[:]}
}

func (w *worldSession) characterSelectPassPackets(now time.Time) []outboundPacket {
	if w == nil || w.characters == nil || w.account <= 0 || !w.eventPolicy().Extra.ExtendedEventsEnabled {
		return nil
	}
	st := w.loadEventUIState(now)
	return []outboundPacket{
		ev516StatusPacket(st.Ext),
		ev516AuxPacket(st.Ext),
		ev802StatusPacket(st.Ext),
	}
}

func (w *worldSession) applyAradRoyalSelection(st *persistedEventUIState, cmdID uint16, plaintext []byte) ([]outboundPacket, bool, error) {
	sel, err := protocol.DecodeAradRoyalSelection(cmdID, plaintext)
	if err != nil {
		return nil, false, nil
	}
	if st.Ext.Ev516RoyalSelected {
		if st.Ext.Ev516RoyalSelector != sel {
			if st.Ext.Ev516RoyalChanged {
				return nil, true, fmt.Errorf("arad royal pass character change limit exhausted")
			}
			st.Ext.Ev516RoyalChanged = true
		}
	} else {
		st.Ext.Ev516RoyalSelected = true
	}
	st.Ext.Ev516RoyalSelector = sel
	_ = w.saveEventUIState(*st)
	return []outboundPacket{
		{"event_516_royal_select_ack", 1, cmdID, protocol.EventActionSuccess(protocol.EventIDAradPass, [10]uint32{1, sel})},
		ev516AuxPacket(st.Ext),
	}, true, nil
}

func (w *worldSession) applyBlitzCharacterSelection(st *persistedEventUIState, cmdID uint16, plaintext []byte) ([]outboundPacket, bool) {
	sel, err := protocol.DecodeBlitzCharacterSelection(cmdID, plaintext)
	if err != nil {
		return nil, false
	}
	st.Ext.Ev802SelectedNode = sel
	st.Ext.Ev802RoleSelected = true
	if st.Ext.Ev802SeasonCounts[0] == 0 {
		st.Ext.Ev802SeasonCounts[0] = 1
	}
	_ = w.saveEventUIState(*st)
	return []outboundPacket{
		{"event_802_select_ack", 1, cmdID, protocol.EventActionSuccess(protocol.EventIDNewCharacterPass, [10]uint32{1, sel})},
		ev802StatusPacket(st.Ext),
	}, true
}

func (w *worldSession) handleCharacterSelectEventCommand(cmdID uint16, plaintext []byte, now time.Time) ([]outboundPacket, bool, error) {
	if w == nil || w.characters == nil || w.account <= 0 || cmdID != protocol.CmdEventQuery || !w.eventPolicy().Extra.ExtendedEventsEnabled {
		return nil, false, nil
	}
	req, err := protocol.DecodeEventCommand(plaintext)
	if err != nil {
		return nil, false, nil
	}
	st := w.loadEventUIState(now)
	switch req.EventID {
	case protocol.EventIDAradPass:
		return w.applyAradRoyalSelection(&st, cmdID, plaintext)
	case protocol.EventIDNewCharacterPass:
		pkts, ok := w.applyBlitzCharacterSelection(&st, cmdID, plaintext)
		return pkts, ok, nil
	default:
		return nil, false, nil
	}
}

func ev802StatusPacket(ext extendedEventState) outboundPacket {
	var s protocol.NewCharacterPassStatus
	if ev802EffectivePaid(ext) {
		s.Control = 1
	} else {
		s.Control = 0
	}
	_ = s.SetLevelProgress(ev802Level(ext.Ev802XP), ext.Ev802XP)
	sel := protocol.BlitzNoSelector
	if ext.Ev802RoleSelected {
		sel = ext.Ev802SelectedNode
	}
	s.SetSelectedRoleNode(sel)
	s.Controls = [2]byte{1, 1}

	dailyIDs := [3]byte{1, 2, 5}
	dailyTargets := [3]uint16{2, 2, 2}
	for i, id := range dailyIDs {
		s.First[i][0] = id
		cnt := ext.Ev802DailyCounts[i]
		if cnt > dailyTargets[i] {
			cnt = dailyTargets[i]
		}
		var state uint32
		if ext.Ev802DailyClaim[i] {
			cnt = dailyTargets[i]
			state = 2
		} else if cnt >= dailyTargets[i] {
			state = 1
		}
		binary.LittleEndian.PutUint32(s.First[i][4:8], uint32(cnt))
		binary.LittleEndian.PutUint32(s.First[i][8:12], state)
	}
	weeklyIDs := [5]byte{1, 4, 5, 6, 7}
	weeklyTargets := [5]uint16{6, 10, 150, 10, 3}
	for i, id := range weeklyIDs {
		s.Second[i][0] = id
		cnt := ext.Ev802WeeklyCounts[i]
		if cnt > weeklyTargets[i] {
			cnt = weeklyTargets[i]
		}
		var state uint32
		if ext.Ev802WeeklyClaim[i] {
			cnt = weeklyTargets[i]
			state = 2
		} else if cnt >= weeklyTargets[i] {
			state = 1
		}
		binary.LittleEndian.PutUint32(s.Second[i][4:8], uint32(cnt))
		binary.LittleEndian.PutUint32(s.Second[i][8:12], state)
	}
	for i := 0; i < 8; i++ {
		binary.LittleEndian.PutUint32(s.Third[i][0:4], uint32(i+1))
		binary.LittleEndian.PutUint32(s.Third[i][4:8], uint32(ext.Ev802SeasonCounts[i]))
	}
	for slot := byte(1); slot <= 40; slot++ {
		if (ext.Ev802FreeMask & (uint64(1) << slot)) != 0 {
			s.FirstFlags[slot] = 1
		}
		if (ext.Ev802PaidMask & (uint64(1) << slot)) != 0 {
			s.LastFlags[slot] = 1
		}
	}
	raw := s.Encode()
	return outboundPacket{"event_802_blitz_pass_status", 0, protocol.NotiNewCharacterPass, raw[:]}
}

func ev511StatusPackets(ext extendedEventState) []outboundPacket {
	encoreRight := byte(0)
	if ext.Ev511Progress >= ev511Tier2Threshold && !ext.Ev511EncoreUsed {
		encoreRight = 1
	}
	return []outboundPacket{
		{
			"event_511_music_status", 0, protocol.NotiEv511MusicStatus,
			protocol.Ev511MusicFestivalStatus(ext.Ev511Progress, ext.Ev511BuffID, ext.Ev511UsedBuffMask, encoreRight, ext.Ev511BuffUseCount, 1, 0, 0),
		},
		{
			"event_511_music_schedule", 0, protocol.NotiEv511MusicSchedule,
			protocol.Ev511MusicFestivalSchedule(1, 0, 0),
		},
	}
}

func ev511VariousBuffAddPacket(buffSlot int16) (outboundPacket, bool) {
	idx := ev511VariousBuffID(buffSlot)
	if idx == 0 {
		return outboundPacket{}, false
	}
	return outboundPacket{
		"event_511_various_buff_add", 0, protocol.NotiVariousBuffAdd,
		protocol.VariousBuffAdd([]protocol.VariousBuffEntry{{BuffIndex: idx}}),
	}, true
}

func ev511VariousBuffRemovePacket(buffSlot int16) (outboundPacket, bool) {
	idx := ev511VariousBuffID(buffSlot)
	if idx == 0 {
		return outboundPacket{}, false
	}
	return outboundPacket{
		"event_511_various_buff_remove", 0, protocol.NotiVariousBuffRemove,
		protocol.VariousBuffRemove([]uint32{idx}),
	}, true
}

func ev514StatusPacket(ext extendedEventState, lastRewards [8]byte) outboundPacket {
	remainingDaily := byte(0)
	if ext.Ev514DailyEarned < ev514DailyLimit {
		remainingDaily = ev514DailyLimit - ext.Ev514DailyEarned
	}
	remainingClears := byte(0)
	if remainingDaily > 0 {
		if ext.Ev514DungeonProg < ev514ClearsPerGift {
			remainingClears = ev514ClearsPerGift - ext.Ev514DungeonProg
		} else {
			remainingClears = ev514ClearsPerGift
		}
	}
	return outboundPacket{
		"event_514_valentine_status", 0, protocol.NotiEv514Valentine,
		protocol.Ev514ValentineStatus(ext.Ev514DailyDraws, ext.Ev514Points, remainingDaily, remainingClears, lastRewards, ext.Ev514AccumMask),
	}
}

func ev320StatusPacket(ext extendedEventState) outboundPacket {
	return outboundPacket{
		"event_320_daily_gift_status", 0, protocol.NotiEv320DailyGift,
		protocol.Ev320DailyGiftStatus(ext.Ev320Claimed),
	}
}

func ev620StatusPacket(ext extendedEventState) outboundPacket {
	claimedThisWeek := byte(0)
	if ext.Ev620ClaimedWeekKey != "" && ext.Ev620ClaimedWeekKey == ext.Ev620WeekKey {
		claimedThisWeek = 1
	}
	var claimedCount byte
	for i := byte(0); i < 5; i++ {
		if (ext.Ev620ClaimedMask & (1 << i)) != 0 {
			claimedCount++
		}
	}
	if claimedCount == 0 && ext.Ev620ClaimedWeeks > 0 {
		claimedCount = ext.Ev620ClaimedWeeks
		if claimedCount > 5 {
			claimedCount = 5
		}
	}
	unlocked := claimedCount
	if ext.Ev620OnlineSec >= ev620WeeklyTargetSec && claimedThisWeek == 0 && unlocked < 5 {
		unlocked++
	}
	return outboundPacket{
		"event_620_weekly_time_status", 0, protocol.NotiEv620WeeklyTime,
		protocol.Ev620WeeklyTimeStatus(ext.Ev620OnlineSec, claimedThisWeek, unlocked, ext.Ev620ClaimedMask),
	}
}

func ev599Weekday(now time.Time) time.Weekday {
	return now.Add(-6 * time.Hour).Weekday()
}

func ev599StatusPacket(ext extendedEventState, now time.Time) outboundPacket {
	return outboundPacket{
		"event_599_attendance_war_status", 0, protocol.NotiEv599AttendanceWar,
		protocol.Ev599AttendanceWarStatus(ext.Ev599OnlineSec, ext.Ev599OnlineSec, ext.Ev599ClaimedDaily, ext.Ev599ClaimedWeekday, int32(ev599Weekday(now))),
	}
}

func ev615StatusPacket(ext extendedEventState) outboundPacket {
	mask := ext.Ev615JarDrawnMask
	mask[0] = 0 // Jar 0 (阿琳) is unlimited and must never mark items sold out.
	// Crash guard for 2022/0929_aradwanderingwithdanjin/shop.xui:
	// The 2022 XUI removed countReward_0..4 so m_countRewards ([rbx+0x540]) is empty (len 0).
	// In JarShopUI::Refresh (0x1405F21E3 -> 0x1404DD680), any claimed bit set in NOTI 2151
	// milestoneMask with totalDraws >= threshold makes 0x1404DD680 return >= 1, indexing
	// m_countRewards[0] at 0x1405F2215 and aborting at 0x1405F2379 -> 0x143919AA0 (0xC0000005).
	// Server-side ext.Ev615MilestoneMask remains persisted for idempotent auto-delivery.
	return outboundPacket{
		"event_615_jar_shop_status", 0, protocol.NotiEv615JarShop,
		protocol.Ev615JarShopStatus(mask, ext.Ev615FreeUsed, ext.Ev615TotalDraws, 0),
	}
}

func ev616StatusPacket(ext extendedEventState) outboundPacket {
	return outboundPacket{
		"event_616_epic_drop_buff_status", 0, protocol.NotiEv616EpicDropBuff,
		protocol.Ev616EpicDropBuffStatus(ext.Ev616Counts, ext.Ev616ActiveBuff, ext.Ev616PartSet),
	}
}

// ev616ElixirBuffType maps Event 615/616 Danjin Epic Drop Buff Elixirs
// ([action type] [epic drop buff event action] <buffType> 1) to their buff slot (1..5).
func ev616ElixirBuffType(tpl uint32) (uint8, bool) {
	switch tpl {
	case 50061242: // only armor
		return 1, true
	case 50061244: // only accessory/special
		return 2, true
	case 50061241: // my weapon
		return 3, true
	case 50061243: // one more epic
		return 4, true
	case 50061245: // specific part set
		return 5, true
	default:
		return 0, false
	}
}

func (w *worldSession) applyEv616Elixir(tpl uint32, applied bool, now time.Time) []outboundPacket {
	buffType, ok := ev616ElixirBuffType(tpl)
	if !ok || w == nil || w.role.ID == 0 || w.characters == nil {
		return nil
	}
	st := w.loadEventUIState(now)
	if applied {
		if st.Ext.Ev616Counts[buffType] < 999 {
			st.Ext.Ev616Counts[buffType]++
		}
		_ = w.saveEventUIState(st)
	}
	return []outboundPacket{ev616StatusPacket(st.Ext)}
}

func ev615ClaimReachedMilestones(
	st *persistedEventUIState,
	grantItem func(key, model string, item eventRewardItem) ([]outboundPacket, error),
) ([]outboundPacket, []uint32, error) {
	var out []outboundPacket
	var claimedIndices []uint32
	for i, reqCnt := range ev615MilestoneCounts {
		bit := uint32(1) << uint(i)
		if st.Ext.Ev615TotalDraws >= reqCnt && (st.Ext.Ev615MilestoneMask&bit) == 0 {
			msPkts, err := grantItem(fmt.Sprintf("ev615_ms:%d", i), "us100-ev615-ms-v1", eventRewardItem{ev615MilestoneRewards[i], 1})
			if err != nil {
				return out, claimedIndices, err
			}
			out = append(out, msPkts...)
			st.Ext.Ev615MilestoneMask |= bit
			claimedIndices = append(claimedIndices, uint32(i))
		}
	}
	return out, claimedIndices, nil
}

func ev502StatusPacket(ext extendedEventState) outboundPacket {
	return outboundPacket{
		"event_502_newbie_party_status", 0, protocol.NotiEv502NewbieParty,
		protocol.Ev502NewbiePartyStatus(
			0,
			ext.Ev502Coin0,
			ext.Ev502Coin1,
			ext.Ev502LoginDays,
			ext.Ev502DungeonClears,
			ext.Ev502LoginClaimed,
			ext.Ev502DungeonClaimed,
		),
	}
}

func pickEv615Entry(pool []ev615JarEntry, drawnMask uint32, limited bool) (int, ev615JarEntry, bool) {
	var totalWeight uint64
	var eligible []int
	for i, entry := range pool {
		if limited && (drawnMask&(uint32(1)<<uint(i))) != 0 {
			continue
		}
		eligible = append(eligible, i)
		w := uint64(entry.Weight)
		if w == 0 {
			w = 1
		}
		totalWeight += w
	}
	if len(eligible) == 0 || totalWeight == 0 {
		return 0, ev615JarEntry{}, false
	}
	var rb [8]byte
	_, _ = rand.Read(rb[:])
	target := binary.LittleEndian.Uint64(rb[:]) % totalWeight
	var acc uint64
	for _, idx := range eligible {
		w := uint64(pool[idx].Weight)
		if w == 0 {
			w = 1
		}
		acc += w
		if target < acc {
			return idx, pool[idx], true
		}
	}
	idx := eligible[len(eligible)-1]
	return idx, pool[idx], true
}

func (w *worldSession) extendedEventInitPackets(pol events.Policy, st persistedEventUIState, now time.Time) []outboundPacket {
	if !pol.Extra.ExtendedEventsEnabled {
		return nil
	}
	var noRewards [8]byte
	for i := range noRewards {
		noRewards[i] = 0xff
	}
	var out []outboundPacket
	out = append(out, ev511StatusPackets(st.Ext)...)
	if st.Ext.Ev511BuffID > 0 && ((st.Ext.Ev511BuffID != 1 && st.Ext.Ev511BuffID != 8) || st.Ext.Ev511BuffUseCount < ev511CooldownMaxUses) {
		if vbPkt, ok := ev511VariousBuffAddPacket(st.Ext.Ev511BuffID); ok {
			out = append(out, vbPkt)
		}
	}
	if w != nil {
		w.lastSyncedPassSig = passSyncSignature(st.Ext)
	}
	// Backfill any unclaimed reached Event 615 draw-count milestones on login/sync,
	// because the live 2022 shop.xui omits the 2021 milestone claim controls.
	if w != nil && w.characters != nil && w.loot != nil && w.role.ID != 0 {
		nowDay := w.activityDay(now)
		ctx := context.Background()
		msPkts, msIdx, msErr := ev615ClaimReachedMilestones(&st, func(key, model string, item eventRewardItem) ([]outboundPacket, error) {
			return w.grantActivityReward(ctx, key, model, 0, item.Template, item.Count, 0, nowDay, 0)
		})
		if msErr == nil && len(msIdx) > 0 {
			_ = w.saveEventUIState(st)
			out = append(out, msPkts...)
		}
	}
	out = append(out,
		ev320StatusPacket(st.Ext),
		ev514StatusPacket(st.Ext, noRewards),
		outboundPacket{"event_518_himan_stella_status", 0, protocol.NotiEv518HimanStella, protocol.Ev518HimanStellaStatus(st.Ext.Ev518Purchased)},
		outboundPacket{"event_519_present_mintai_status", 0, protocol.NotiEv519PresentMintai, protocol.Ev519PresentMintaiStatus(st.Ext.Ev519Progress, st.Ext.Ev519Made)},
		ev599StatusPacket(st.Ext, now),
		ev615StatusPacket(st.Ext),
		ev616StatusPacket(st.Ext),
		ev620StatusPacket(st.Ext),
		ev502StatusPacket(st.Ext),
		outboundPacket{"event_413_friend_info", 0, protocol.NotiEv413FriendInfo, protocol.Ev413FriendInfo(0, 0, -1, -1)},
		outboundPacket{"event_878_17th_birthday_status", 0, protocol.NotiEv878Birthday17th, protocol.Ev878Birthday17thStatus(1, st.Ext.Ev878Progress, st.Ext.Ev878Claimed)},
		ev516StatusPacket(st.Ext),
		ev516AuxPacket(st.Ext),
		ev802StatusPacket(st.Ext),
	)
	return out
}

func (w *worldSession) advanceExtendedEventClear(st *persistedEventUIState, clear dungeonClearSummary) []outboundPacket {
	var out []outboundPacket
	// 511 Music Festival: preparation progress (+1 per clear up to 20), milestone rewards, flyers & cooldown run counter
	emit511Status := false
	if st.Ext.Ev511Progress < ev511MaxProgress {
		st.Ext.Ev511Progress++
		emit511Status = true
	}
	if (st.Ext.Ev511BuffID == 1 || st.Ext.Ev511BuffID == 8) && st.Ext.Ev511BuffUseCount < ev511CooldownMaxUses {
		st.Ext.Ev511BuffUseCount++
		emit511Status = true
		if st.Ext.Ev511BuffUseCount >= ev511CooldownMaxUses {
			if remPkt, ok := ev511VariousBuffRemovePacket(st.Ext.Ev511BuffID); ok {
				out = append(out, remPkt)
			}
		}
	}
	if emit511Status {
		out = append(out, ev511StatusPackets(st.Ext)...)
	}
	if w != nil && w.characters != nil && w.loot != nil && w.role.ID != 0 {
		now := time.Now()
		day := w.activityDay(now)
		ctx := context.Background()
		for i, thresh := range []int16{5, 10, 15} {
			if st.Ext.Ev511Progress >= thresh && (st.Ext.Ev511RewardMask&(1<<i)) == 0 {
				if pkts, err := w.grantActivityReward(ctx, fmt.Sprintf("ev511_reward:%d", i), "us100-ev511-reward-v1", 0, ev511TicketItem, 4, 0, day, 0); err == nil {
					out = append(out, pkts...)
					st.Ext.Ev511RewardMask |= 1 << i
				}
			}
		}
		flyerSeq := st.Ext.Ev511FlyerDropSeq + 1
		if pkts, err := w.grantActivityReward(ctx, fmt.Sprintf("ev511_clear_flyer:%d", flyerSeq), "us100-ev511-flyer-v1", 0, ev511FlyerItem, 1, 0, day, 0); err == nil {
			st.Ext.Ev511FlyerDropSeq = flyerSeq
			out = append(out, pkts...)
		}
	}
	// 514 Valentine: 2 clears -> +1 daily draw (cap 5 earned/day)
	if st.Ext.Ev514DailyEarned < ev514DailyLimit {
		st.Ext.Ev514DungeonProg++
		if st.Ext.Ev514DungeonProg >= ev514ClearsPerGift {
			st.Ext.Ev514DungeonProg = 0
			st.Ext.Ev514DailyEarned++
			st.Ext.Ev514DailyDraws++
		}
		var noRewards [8]byte
		for i := range noRewards {
			noRewards[i] = 0xff
		}
		out = append(out, ev514StatusPacket(st.Ext, noRewards))
	}
	// 518 / 519: grant event coin & crafting material drops on clear
	if w != nil && w.characters != nil && w.loot != nil && w.role.ID != 0 {
		now := time.Now()
		day := w.activityDay(now)
		ctx := context.Background()
		matSeq := st.Ext.Ev519MatDropSeq + 1
		if pkts, err := w.grantActivityReward(ctx, fmt.Sprintf("ev519_clear_mat:%d", matSeq), "us100-ev519-mat-v1", 0, ev519MaterialItem, 15, 0, day, 0); err == nil {
			st.Ext.Ev519MatDropSeq = matSeq
			out = append(out, pkts...)
		}
		coinSeq := st.Ext.Ev518DropSeq + 1
		if pkts, err := w.grantActivityReward(ctx, fmt.Sprintf("ev518_clear_coin:%d", coinSeq), "us100-ev518-coin-drop-v1", 0, ev518CoinItem, 30, 0, day, 0); err == nil {
			st.Ext.Ev518DropSeq = coinSeq
			out = append(out, pkts...)
		}
	}
	// 878 17th Birthday: dungeon & kill missions
	for _, slot := range []int{3, 4, 14, 16} {
		if st.Ext.Ev878Progress[slot] < ev878MissionGoals[slot] {
			st.Ext.Ev878Progress[slot]++
		}
	}
	out = append(out, outboundPacket{
		"event_878_17th_birthday_status", 0, protocol.NotiEv878Birthday17th,
		protocol.Ev878Birthday17thStatus(1, st.Ext.Ev878Progress, st.Ext.Ev878Claimed),
	})
	// 516 Arad Pass (+100 EXP & normal/royal mission counts)
	addEv516PassXP(&st.Ext, 100)
	st.Ext.Ev516MissionCounts[0]++
	if clear.Rank >= dungeonRankS {
		st.Ext.Ev516MissionCounts[1]++
		if st.Ext.Ev516MissionCounts[1]%3 == 0 {
			addEv516PassXP(&st.Ext, 100)
		}
	}
	st.Ext.Ev516MissionCounts[2]++
	if st.Ext.Ev516MissionCounts[2]%3 == 0 {
		addEv516PassXP(&st.Ext, 50)
	}
	if clear.DungeonID == catalog.WisdomDungeonID || (w != nil && w.activeDungeon != nil && w.activeDungeon.HasHellRoom) {
		st.Ext.Ev516MissionCounts[3]++
		if st.Ext.Ev516MissionCounts[3]%3 == 0 {
			addEv516PassXP(&st.Ext, 50)
		}
	}
	st.Ext.Ev516MissionCounts[6]++
	if st.Ext.Ev516MissionCounts[6]%3 == 0 {
		addEv516PassXP(&st.Ext, 100)
	}
	st.Ext.Ev516MissionCounts[7]++
	if st.Ext.Ev516MissionCounts[7]%3 == 0 {
		addEv516PassXP(&st.Ext, 100)
	}
	st.Ext.Ev516RoyalMissionCounts[0]++
	if st.Ext.Ev516RoyalMissionCounts[0]%100 == 0 {
		addEv516PassXP(&st.Ext, 600)
	}
	if clear.Rank >= dungeonRankSSS {
		st.Ext.Ev516RoyalMissionCounts[2]++
		if st.Ext.Ev516RoyalMissionCounts[2]%20 == 0 {
			addEv516PassXP(&st.Ext, 600)
		}
	}
	st.Ext.Ev516RoyalMissionCounts[3]++
	if st.Ext.Ev516RoyalMissionCounts[3]%20 == 0 {
		addEv516PassXP(&st.Ext, 600)
	}
	out = append(out, ev516StatusPacket(st.Ext))
	// 802 Blitz Pass (+100 EXP & daily/weekly/season dungeon counts)
	if st.Ext.Ev802XP < 20700 {
		st.Ext.Ev802XP += 100
		if st.Ext.Ev802XP > 20700 {
			st.Ext.Ev802XP = 20700
		}
	}
	if st.Ext.Ev802DailyCounts[0] < 2 {
		st.Ext.Ev802DailyCounts[0]++
	}
	if clear.Rank >= dungeonRankS && st.Ext.Ev802DailyCounts[1] < 2 {
		st.Ext.Ev802DailyCounts[1]++
	}
	if st.Ext.Ev802DailyCounts[2] < 2 {
		st.Ext.Ev802DailyCounts[2]++
	}
	if st.Ext.Ev802WeeklyCounts[1] < 10 {
		st.Ext.Ev802WeeklyCounts[1]++
	}
	if st.Ext.Ev802WeeklyCounts[3] < 10 {
		st.Ext.Ev802WeeklyCounts[3]++
	}
	if st.Ext.Ev802SeasonCounts[2] < 10 {
		st.Ext.Ev802SeasonCounts[2]++
	}
	if clear.Rank >= dungeonRankS && st.Ext.Ev802SeasonCounts[3] < 3 {
		st.Ext.Ev802SeasonCounts[3]++
	}
	if st.Ext.Ev802SeasonCounts[6] < 1 {
		st.Ext.Ev802SeasonCounts[6] = 1
	}
	out = append(out, ev802StatusPacket(st.Ext))
	// 502 Newbie Party (Always Welcome! Season 5): advance weekly proper dungeon clears,
	// award Warm Greetings (50009127) & Budding Sprout (50009126) up to 300/week each,
	// and push NOTI 1872 so both HUD badges refresh immediately.
	if st.Ext.Ev502DungeonClears < ev502DungeonTarget {
		st.Ext.Ev502DungeonClears++
	}
	var addCoin0, addCoin1 uint32
	if st.Ext.Ev502Coin0 < ev502WeeklyCoinLimit {
		addCoin0 = ev502ClearCoinGrant
		if rem := ev502WeeklyCoinLimit - st.Ext.Ev502Coin0; addCoin0 > rem {
			addCoin0 = rem
		}
		st.Ext.Ev502Coin0 += addCoin0
	}
	if st.Ext.Ev502Coin1 < ev502WeeklyCoinLimit {
		addCoin1 = ev502ClearCoinGrant
		if rem := ev502WeeklyCoinLimit - st.Ext.Ev502Coin1; addCoin1 > rem {
			addCoin1 = rem
		}
		st.Ext.Ev502Coin1 += addCoin1
	}
	if (addCoin0 > 0 || addCoin1 > 0) && w != nil && w.characters != nil && w.loot != nil && w.role.ID != 0 {
		now := time.Now()
		day := w.activityDay(now)
		ctx := context.Background()
		seq := st.Ext.Ev502DropSeq + 1
		st.Ext.Ev502DropSeq = seq
		if addCoin0 > 0 {
			if pkts, err := w.grantActivityReward(ctx, fmt.Sprintf("ev502_clear_coin0:%s:%d", st.Ext.Ev502WeekKey, seq), "us100-ev502-coin-v1", 0, ev502WarmGreetingItem, addCoin0, 0, day, 0); err == nil {
				out = append(out, pkts...)
			}
		}
		if addCoin1 > 0 {
			if pkts, err := w.grantActivityReward(ctx, fmt.Sprintf("ev502_clear_coin1:%s:%d", st.Ext.Ev502WeekKey, seq), "us100-ev502-coin-v1", 0, ev502BuddingSproutItem, addCoin1, 0, day, 0); err == nil {
				out = append(out, pkts...)
			}
		}
	}
	out = append(out, ev502StatusPacket(st.Ext))
	// 616 Epic Drop Buff: consume 1 charge on Wisdom's Guide (100000151), Rift Observer (100002511), or Guide of Extinction (100002512) clear.
	if (clear.DungeonID == catalog.WisdomDungeonID || clear.DungeonID == 100002511 || clear.DungeonID == 100002512) &&
		st.Ext.Ev616ActiveBuff >= 1 && st.Ext.Ev616ActiveBuff <= 5 &&
		st.Ext.Ev616Counts[st.Ext.Ev616ActiveBuff] > 0 {
		consumedBuff := st.Ext.Ev616ActiveBuff
		st.Ext.Ev616Counts[consumedBuff]--
		if st.Ext.Ev616Counts[consumedBuff] == 0 {
			st.Ext.Ev616ActiveBuff = 0
		}
		if consumedBuff == 4 && w != nil && w.characters != nil && w.loot != nil && w.role.ID != 0 {
			now := time.Now()
			day := w.activityDay(now)
			runKey := fmt.Sprintf("ev616_bonus_epic:%d:%d", clear.DungeonID, now.UnixNano())
			if w.activeDungeon != nil && w.activeDungeon.RunID != "" {
				runKey = fmt.Sprintf("ev616_bonus_epic:%s", w.activeDungeon.RunID)
			}
			if pkts, err := w.grantActivityReward(context.Background(), runKey, "us100-ev616-bonus-v1", 0, 50061225, 18, 0, day, 0); err == nil {
				out = append(out, pkts...)
			}
		}
		out = append(out, ev616StatusPacket(st.Ext))
	}
	return out
}

func addEv516PassXP(ext *extendedEventState, delta uint32) {
	if ext == nil || delta == 0 || ext.Ev516XP >= protocol.AradPassMaxXP {
		return
	}
	ext.Ev516XP += delta
	if ext.Ev516XP > protocol.AradPassMaxXP {
		ext.Ev516XP = protocol.AradPassMaxXP
	}
}

func (w *worldSession) extendedEventsActive() bool {
	return w != nil && w.account != 0 && w.characters != nil && w.eventPolicy().Extra.ExtendedEventsEnabled
}

func (w *worldSession) onPassWisdomClear(now time.Time) []outboundPacket {
	if !w.extendedEventsActive() {
		return nil
	}
	st := w.loadEventUIState(now)
	st.Ext.Ev516MissionCounts[3]++
	if st.Ext.Ev516MissionCounts[3]%3 == 0 {
		addEv516PassXP(&st.Ext, 50)
	}
	st.Ext.Ev516RoyalMissionCounts[0]++
	if st.Ext.Ev516RoyalMissionCounts[0]%100 == 0 {
		addEv516PassXP(&st.Ext, 600)
	}
	_ = w.saveEventUIState(st)
	return []outboundPacket{ev516StatusPacket(st.Ext)}
}

func (w *worldSession) onPassSeriaPortalWarp(now time.Time) []outboundPacket {
	if !w.extendedEventsActive() {
		return nil
	}
	st := w.loadEventUIState(now)
	st.Ext.Ev516MissionCounts[4]++
	addEv516PassXP(&st.Ext, 50)
	_ = w.saveEventUIState(st)
	return []outboundPacket{ev516StatusPacket(st.Ext)}
}

func (w *worldSession) onPassGoldCardFlip(now time.Time) []outboundPacket {
	if !w.extendedEventsActive() {
		return nil
	}
	st := w.loadEventUIState(now)
	st.Ext.Ev516MissionCounts[5]++
	if st.Ext.Ev516MissionCounts[5]%3 == 0 {
		addEv516PassXP(&st.Ext, 50)
	}
	if st.Ext.Ev802WeeklyCounts[4] < 3 {
		st.Ext.Ev802WeeklyCounts[4]++
	}
	_ = w.saveEventUIState(st)
	return []outboundPacket{ev516StatusPacket(st.Ext), ev802StatusPacket(st.Ext)}
}

func (w *worldSession) onPassDisjoint(itemCount uint16, now time.Time) []outboundPacket {
	if itemCount == 0 || !w.extendedEventsActive() {
		return nil
	}
	st := w.loadEventUIState(now)
	prevClears := st.Ext.Ev516RoyalMissionCounts[1] / 100
	if uint32(st.Ext.Ev516RoyalMissionCounts[1])+uint32(itemCount) > 0xffff {
		st.Ext.Ev516RoyalMissionCounts[1] = 0xffff
	} else {
		st.Ext.Ev516RoyalMissionCounts[1] += itemCount
	}
	newClears := st.Ext.Ev516RoyalMissionCounts[1] / 100
	if newClears > prevClears {
		addEv516PassXP(&st.Ext, uint32(newClears-prevClears)*600)
	}
	out := []outboundPacket{ev516StatusPacket(st.Ext)}
	if st.Ext.Ev878Progress[11] < ev878MissionGoals[11] {
		st.Ext.Ev878Progress[11] = ev878MissionGoals[11]
		out = append(out, outboundPacket{
			"event_878_17th_birthday_status", 0, protocol.NotiEv878Birthday17th,
			protocol.Ev878Birthday17thStatus(1, st.Ext.Ev878Progress, st.Ext.Ev878Claimed),
		})
	}
	_ = w.saveEventUIState(st)
	return out
}

func (w *worldSession) onPassMonsterKill(now time.Time) []outboundPacket {
	if !w.extendedEventsActive() {
		return nil
	}
	st := w.loadEventUIState(now)
	if st.Ext.Ev802WeeklyCounts[2] >= 150 {
		return nil
	}
	st.Ext.Ev802WeeklyCounts[2]++
	_ = w.saveEventUIState(st)
	if st.Ext.Ev802WeeklyCounts[2] == 150 {
		return []outboundPacket{ev802StatusPacket(st.Ext)}
	}
	return nil
}

func (w *worldSession) handleEv514ValentineCommand(ctx context.Context, plaintext []byte, now time.Time) ([]outboundPacket, error) {
	if w == nil || w.characters == nil || w.loot == nil || w.role.ID == 0 {
		return nil, fmt.Errorf("world session not ready for event 514")
	}
	action, arg, err := protocol.DecodeEv514ValentineCommand(plaintext)
	if err != nil {
		return nil, err
	}
	st := w.loadEventUIState(now)
	day := w.activityDay(now)
	var out []outboundPacket
	var last [8]byte
	for i := range last {
		last[i] = 0xff
	}

	switch action {
	case 0: // Draw 1..5 lottery rolls (0x14067c8e1, arg = roll count 1..5)
		count := int(arg)
		if count <= 0 || count > 5 {
			count = 1
		}
		if st.Ext.Ev514DailyDraws == 0 {
			return []outboundPacket{ev514StatusPacket(st.Ext, last)}, nil
		}
		if count > int(st.Ext.Ev514DailyDraws) {
			count = int(st.Ext.Ev514DailyDraws)
		}
		for i := 0; i < count; i++ {
			var rb [1]byte
			_, _ = rand.Read(rb[:])
			slotIdx := int(rb[0]) % len(ev514LotteryPool)
			last[i] = byte(slotIdx)
			st.Ext.Ev514DailyDraws--
			st.Ext.Ev514Points++
			st.Ext.Ev514DrawSeq++
			key := fmt.Sprintf("ev514_lotto:seq:%d", st.Ext.Ev514DrawSeq)
			pkts, gerr := w.grantActivityReward(ctx, key, "us100-ev514-lotto-v1", 0, ev514LotteryPool[slotIdx], 1, 0, day, 0)
			if gerr != nil {
				return nil, gerr
			}
			out = append(out, pkts...)
		}
		_ = w.saveEventUIState(st)
		out = append(out, ev514StatusPacket(st.Ext, last))
		return out, nil

	case 1: // Claim cumulative emoticon reward (0x14067c7d5, arg = idx 0..7, costs 6 pts each)
		idx := int(arg)
		if idx < 0 || idx >= len(ev514AccumRewards) {
			return []outboundPacket{ev514StatusPacket(st.Ext, last)}, nil
		}
		const costPts = 6
		if st.Ext.Ev514Points >= costPts && (st.Ext.Ev514AccumMask&(1<<idx)) == 0 {
			key := fmt.Sprintf("ev514_accum:%d", idx)
			pkts, gerr := w.grantActivityReward(ctx, key, "us100-ev514-accum-v1", 0, ev514AccumRewards[idx], 1, 0, day, 0)
			if gerr != nil {
				return nil, gerr
			}
			out = append(out, pkts...)
			st.Ext.Ev514Points -= costPts
			st.Ext.Ev514AccumMask |= 1 << idx
			_ = w.saveEventUIState(st)
		}
		out = append(out, ev514StatusPacket(st.Ext, last))
		return out, nil

	default:
		out = append(out, ev514StatusPacket(st.Ext, last))
		return out, nil
	}
}

func (w *worldSession) claimEv599Rewards(
	st *persistedEventUIState,
	wantDaily30m, wantExtra60m bool,
	day string,
	now time.Time,
	grantItem func(eventKey, model string, item eventRewardItem) ([]outboundPacket, error),
) ([]outboundPacket, error) {
	const ev599GraceSec uint32 = 5
	var out []outboundPacket
	if wantDaily30m && !st.Ext.Ev599ClaimedDaily && st.Ext.Ev599OnlineSec+ev599GraceSec >= ev599DailyTargetSec {
		if st.Ext.Ev599OnlineSec < ev599DailyTargetSec {
			st.Ext.Ev599OnlineSec = ev599DailyTargetSec
		}
		wd := int(ev599Weekday(now))
		pkts, err := grantItem(fmt.Sprintf("ev599_daily:%s", day), "us100-ev599-daily-v1", eventRewardItem{ev599WeekdayRewards[wd], 1})
		if err != nil {
			return nil, err
		}
		out = append(out, pkts...)
		st.Ext.Ev599ClaimedDaily = true
	}
	if wantExtra60m && !st.Ext.Ev599ClaimedWeekday && st.Ext.Ev599OnlineSec+ev599GraceSec >= ev599WeekdayTargetSec {
		if st.Ext.Ev599OnlineSec < ev599WeekdayTargetSec {
			st.Ext.Ev599OnlineSec = ev599WeekdayTargetSec
		}
		pkts, err := grantItem(fmt.Sprintf("ev599_weekday:%s", day), "us100-ev599-weekday-v1", ev599ExtraReward)
		if err != nil {
			return nil, err
		}
		out = append(out, pkts...)
		st.Ext.Ev599ClaimedWeekday = true
	}
	return out, nil
}

func (w *worldSession) handleEv599AttendanceWarCommand(ctx context.Context, plaintext []byte, now time.Time) ([]outboundPacket, error) {
	if w == nil || w.characters == nil || w.loot == nil || w.role.ID == 0 {
		return nil, fmt.Errorf("world session not ready for event 599")
	}
	kind, err := protocol.DecodeEv599AttendanceWarCommand(plaintext)
	if err != nil {
		return nil, err
	}
	st := w.loadEventUIState(now)
	w.advanceOnlineEventTime(&st, now)
	day := w.activityDay(now)
	grantItem := func(eventKey, model string, item eventRewardItem) ([]outboundPacket, error) {
		return w.grantActivityReward(ctx, eventKey, model, 0, item.Template, item.Count, 0, day, 0)
	}
	out, err := w.claimEv599Rewards(&st, kind == 0, kind == 1, day, now, grantItem)
	if err != nil {
		return nil, err
	}
	_ = w.saveEventUIState(st)
	out = append(out, ev599StatusPacket(st.Ext, now))
	return out, nil
}

func (w *worldSession) handleEv320DailyGiftCommand(ctx context.Context, now time.Time) ([]outboundPacket, error) {
	if w == nil || w.characters == nil || w.loot == nil || w.role.ID == 0 {
		return nil, fmt.Errorf("world session not ready for event 320")
	}
	st := w.loadEventUIState(now)
	day := w.activityDay(now)
	var out []outboundPacket
	if !st.Ext.Ev320Claimed {
		pkts, err := w.grantActivityReward(ctx, fmt.Sprintf("ev320_ui_gift:%s", day), "us100-ev320-ui-gift-v1", 0, ev320GiftItem, 5, 0, day, 0)
		if err != nil {
			return nil, err
		}
		out = append(out, pkts...)
		st.Ext.Ev320Claimed = true
		_ = w.saveEventUIState(st)
	}
	out = append(out,
		outboundPacket{"event_320_daily_gift_ack", 1, protocol.CmdEv320DailyGift, []byte{1}},
		ev320StatusPacket(st.Ext),
	)
	return out, nil
}

func (w *worldSession) handleEv802Cmd1832(ctx context.Context, body []byte, now time.Time) ([]outboundPacket, error) {
	act, err := protocol.DecodeNewCharacterPassUIAction(body)
	if err != nil {
		return nil, err
	}
	st := w.loadEventUIState(now)
	switch act.Action {
	case 0x0c, 1: // Unlock / acknowledge Blitz pass UI
		if !st.Ext.Ev802RoleSelected {
			st.Ext.Ev802RoleSelected = true
		}
		_ = w.saveEventUIState(st)
	}
	return []outboundPacket{ev802StatusPacket(st.Ext)}, nil
}

func (w *worldSession) handleExtendedEventCommand(
	ctx context.Context,
	cmdID uint16,
	req protocol.EventCommand,
	plaintext []byte,
	now time.Time,
	st *persistedEventUIState,
	grantItem func(eventKey, model string, item eventRewardItem) ([]outboundPacket, error),
) ([]outboundPacket, bool, error) {
	arg := func(i int) uint32 {
		if i >= 0 && i < len(req.Args) {
			return req.Args[i]
		}
		return 0
	}
	day := w.activityDay(now)
	var out []outboundPacket

	switch req.EventID {
	case uint32(protocol.EventIDMusicFestival): // 511
		sub := arg(0)
		switch sub {
		case 0: // Select festival buff [511, 0, buffSlot]
			slot := ev511NormalizeBuffSlot(int16(arg(1)))
			minSlot, maxSlot := int16(1), int16(7)
			if st.Ext.Ev511Progress >= ev511Tier2Threshold {
				minSlot, maxSlot = 8, 14
			}
			inTier := slot >= minSlot && slot <= maxSlot
			alreadyUsedWeekly := slot > 0 && (st.Ext.Ev511UsedBuffMask&(uint32(1)<<uint(slot))) != 0
			if !inTier || st.Ext.Ev511BuffID != 0 || alreadyUsedWeekly {
				out = append(out, outboundPacket{"event_511_refused", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)})
				out = append(out, ev511StatusPackets(st.Ext)...)
				return out, true, nil
			}
			st.Ext.Ev511BuffID = slot
			st.Ext.Ev511UsedBuffMask |= uint32(1) << uint(slot)
			st.Ext.Ev511BuffUseCount = 0
			_ = w.saveEventUIState(*st)
			out = append(out, outboundPacket{"event_511_ack", 1, cmdID, protocol.EventActionSuccess(req.EventID, [10]uint32{sub, uint32(slot)})})
			out = append(out, ev511StatusPackets(st.Ext)...)
			if vbPkt, ok := ev511VariousBuffAddPacket(slot); ok {
				out = append(out, vbPkt)
			}
			return out, true, nil

		case 1: // Encore weekly buff reset [511, 1] (costs 4x 50061837 flyer at >=75% progress)
			if st.Ext.Ev511Progress < ev511Tier2Threshold || st.Ext.Ev511EncoreUsed || st.Ext.Ev511UsedBuffMask == 0 {
				out = append(out, outboundPacket{"event_511_encore_refused", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)})
				out = append(out, ev511StatusPackets(st.Ext)...)
				return out, true, nil
			}
			flyerPkts, paid, cerr := w.consumeBagMaterial(ctx, fmt.Sprintf("ev511_encore:%s", st.Ext.Ev511WeekKey), "us100-ev511-encore-v1", ev511FlyerItem, ev511EncoreFlyerCost)
			if cerr != nil {
				return nil, true, cerr
			}
			if !paid {
				out = append(out, outboundPacket{"event_511_no_flyer", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)})
				out = append(out, ev511StatusPackets(st.Ext)...)
				return out, true, nil
			}
			out = append(out, flyerPkts...)
			if prevBuff := st.Ext.Ev511BuffID; prevBuff > 0 {
				if remPkt, ok := ev511VariousBuffRemovePacket(prevBuff); ok {
					out = append(out, remPkt)
				}
			}
			st.Ext.Ev511BuffID = 0
			st.Ext.Ev511UsedBuffMask = 0
			st.Ext.Ev511BuffUseCount = 0
			st.Ext.Ev511EncoreUsed = true
			_ = w.saveEventUIState(*st)
			out = append(out, outboundPacket{"event_511_encore_ack", 1, cmdID, protocol.EventActionSuccess(req.EventID, [10]uint32{1, 0})})
			out = append(out, ev511StatusPackets(st.Ext)...)
			return out, true, nil

		default:
			out = append(out, outboundPacket{"event_511_refused", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)})
			out = append(out, ev511StatusPackets(st.Ext)...)
			return out, true, nil
		}

	case uint32(protocol.EventIDHimanStellaNewSong): // 518
		nodeIdx := arg(0)
		if nodeIdx < 32 {
			spec := ev518NodeSpecs[nodeIdx]
			eligible := spec.Limit < 0 || int(st.Ext.Ev518Purchased[nodeIdx]) < spec.Limit
			for _, prev := range spec.Prev {
				if st.Ext.Ev518Purchased[prev] == 0 {
					eligible = false
					break
				}
			}
			if !eligible {
				return []outboundPacket{
					{"event_518_refused", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)},
					outboundPacket{"event_518_himan_stella_status", 0, protocol.NotiEv518HimanStella, protocol.Ev518HimanStellaStatus(st.Ext.Ev518Purchased)},
				}, true, nil
			}
			nextCnt := st.Ext.Ev518Purchased[nodeIdx] + 1
			coinPkts, paid, cerr := w.consumeBagMaterial(ctx, fmt.Sprintf("ev518_coin:%d:%d", nodeIdx, nextCnt), "us100-ev518-coin-v1", ev518CoinItem, spec.Price)
			if cerr != nil {
				return nil, true, cerr
			}
			if !paid {
				return []outboundPacket{
					{"event_518_no_coin", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)},
					outboundPacket{"event_518_himan_stella_status", 0, protocol.NotiEv518HimanStella, protocol.Ev518HimanStellaStatus(st.Ext.Ev518Purchased)},
				}, true, nil
			}
			out = append(out, coinPkts...)
			pkts, err := grantItem(fmt.Sprintf("ev518_node:%d:%d", nodeIdx, nextCnt), "us100-ev518-roadmap-v1", spec.Reward)
			if err != nil {
				return nil, true, err
			}
			out = append(out, pkts...)
			st.Ext.Ev518Purchased[nodeIdx] = nextCnt
			_ = w.saveEventUIState(*st)
		}
		out = append(out,
			outboundPacket{"event_518_ack", 1, cmdID, protocol.EventActionSuccess(req.EventID, [10]uint32{nodeIdx, arg(1)})},
			outboundPacket{"event_518_himan_stella_status", 0, protocol.NotiEv518HimanStella, protocol.Ev518HimanStellaStatus(st.Ext.Ev518Purchased)},
		)
		return out, true, nil

	case uint32(protocol.EventIDPresentForMintai): // 519
		slotIdx := arg(0)
		count := arg(1)
		if slotIdx < 9 {
			eligible := true
			var remaining uint32
			if slotIdx < 8 {
				if st.Ext.Ev519Made[slotIdx] != 0 || st.Ext.Ev519Progress[slotIdx] >= 150 {
					eligible = false
				} else {
					remaining = 150 - st.Ext.Ev519Progress[slotIdx]
				}
			} else {
				for i := 0; i < 8; i++ {
					if st.Ext.Ev519Made[i] == 0 {
						eligible = false
						break
					}
				}
				if eligible {
					remaining = 100 - (st.Ext.Ev519Progress[8] % 100)
				}
			}
			if eligible && remaining > 0 {
				if count == 0 {
					count = remaining
					if b, err := inventory.ReadBag(w.role.State); err == nil {
						owned := w.space2ATemplateTotal(b, ev519MaterialItem)
						if owned > 0 && owned < count {
							count = owned
						}
					}
				}
				if count > remaining {
					count = remaining
				}
				matKey := fmt.Sprintf("ev519_mat:%d:%d", slotIdx, st.Ext.Ev519Progress[slotIdx]+count)
				if slotIdx == 8 {
					matKey = fmt.Sprintf("ev519_mat:8:%d:%d", st.Ext.Ev519Made[8], st.Ext.Ev519Progress[8]+count)
				}
				matPkts, paid, cerr := w.consumeBagMaterial(ctx, matKey, "us100-ev519-mat-v1", ev519MaterialItem, count)
				if cerr != nil {
					return nil, true, cerr
				}
				if !paid {
					return []outboundPacket{
						{"event_519_no_mat", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)},
						outboundPacket{"event_519_present_mintai_status", 0, protocol.NotiEv519PresentMintai, protocol.Ev519PresentMintaiStatus(st.Ext.Ev519Progress, st.Ext.Ev519Made)},
					}, true, nil
				}
				out = append(out, matPkts...)
				st.Ext.Ev519Progress[slotIdx] += count
				if slotIdx < 8 {
					for tIdx, tier := range ev519SlotTiers[slotIdx] {
						if st.Ext.Ev519Progress[slotIdx] >= tier.Threshold && (st.Ext.Ev519MilestoneMask[slotIdx]&(1<<tIdx)) == 0 {
							pkts, err := grantItem(fmt.Sprintf("ev519_gift:%d:%d:%d", slotIdx, tIdx, tier.Threshold), "us100-ev519-mintai-v1", tier.Reward)
							if err != nil {
								return nil, true, err
							}
							out = append(out, pkts...)
							st.Ext.Ev519MilestoneMask[slotIdx] |= 1 << tIdx
						}
					}
					if st.Ext.Ev519Progress[slotIdx] >= 150 {
						st.Ext.Ev519Made[slotIdx] = 1
					}
				} else {
					for st.Ext.Ev519Progress[8] >= 100 {
						st.Ext.Ev519Progress[8] -= 100
						st.Ext.Ev519Made[8]++
						pkts, err := grantItem(fmt.Sprintf("ev519_dreamcatcher:%d", st.Ext.Ev519Made[8]), "us100-ev519-mintai-v1", ev519SlotTiers[8][0].Reward)
						if err != nil {
							return nil, true, err
						}
						out = append(out, pkts...)
					}
				}
				_ = w.saveEventUIState(*st)
			}
		}
		out = append(out,
			outboundPacket{"event_519_ack", 1, cmdID, protocol.EventActionSuccess(req.EventID, [10]uint32{slotIdx, count})},
			outboundPacket{"event_519_present_mintai_status", 0, protocol.NotiEv519PresentMintai, protocol.Ev519PresentMintaiStatus(st.Ext.Ev519Progress, st.Ext.Ev519Made)},
		)
		return out, true, nil

	case uint32(protocol.EventIDAttendanceWar): // 599
		w.advanceOnlineEventTime(st, now)
		kind := arg(1)
		pkts, err := w.claimEv599Rewards(st, kind == 0 || kind == 1, kind == 0 || kind == 2, day, now, grantItem)
		if err != nil {
			return nil, true, err
		}
		out = append(out, pkts...)
		_ = w.saveEventUIState(*st)
		out = append(out,
			outboundPacket{"event_599_ack", 1, cmdID, protocol.EventActionSuccess(req.EventID, [10]uint32{arg(0), kind})},
			ev599StatusPacket(st.Ext, now),
		)
		return out, true, nil

	case uint32(protocol.EventIDWeeklyTimeAttendance): // 620
		w.advanceOnlineEventTime(st, now)
		week := st.Ext.Ev620WeekKey
		sub := arg(0)
		stage := int(st.Ext.Ev620ClaimedWeeks)
		if sub == 3 {
			stage = int(arg(1))
		}
		if st.Ext.Ev620OnlineSec >= ev620WeeklyTargetSec &&
			st.Ext.Ev620ClaimedWeekKey != week &&
			stage >= 0 && stage < len(ev620WeeklyRewards) &&
			(st.Ext.Ev620ClaimedMask&(1<<stage)) == 0 {
			pkts, err := grantItem(
				fmt.Sprintf("ev620_week:%s:%d", week, stage),
				"us100-ev620-weekly-v1",
				eventRewardItem{Template: ev620WeeklyRewards[stage], Count: 1},
			)
			if err != nil {
				return nil, true, err
			}
			out = append(out, pkts...)
			st.Ext.Ev620ClaimedMask |= 1 << stage
			st.Ext.Ev620ClaimedWeeks++
			st.Ext.Ev620ClaimedWeekKey = week
			_ = w.saveEventUIState(*st)
		}
		out = append(out,
			outboundPacket{"event_620_ack", 1, cmdID, protocol.EventActionSuccess(req.EventID, [10]uint32{uint32(st.Ext.Ev620ClaimedWeeks), arg(1)})},
			ev620StatusPacket(st.Ext),
		)
		return out, true, nil

	case uint32(protocol.EventIDJarShop): // 615
		sub := arg(0)
		switch sub {
		case 1: // Open jar [615, 1, jarIdx], 0-based jarIdx in 0..3
			jarIdx := arg(1)
			if jarIdx > 3 {
				return []outboundPacket{
					{"event_615_refused", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)},
					ev615StatusPacket(st.Ext),
				}, true, nil
			}
			limited := jarIdx >= 1
			pickedIdx, picked, ok := pickEv615Entry(ev615JarPools[jarIdx], st.Ext.Ev615JarDrawnMask[jarIdx], limited)
			if !ok {
				return []outboundPacket{
					{"event_615_sold_out", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)},
					ev615StatusPacket(st.Ext),
				}, true, nil
			}
			useFree := jarIdx == 0 && !st.Ext.Ev615FreeUsed
			nextSeq := st.Ext.Ev615DrawSeq + 1
			if !useFree {
				coinKey := fmt.Sprintf("ev615_coin:%d", nextSeq)
				matPkts, paid, cerr := w.consumeBagMaterial(ctx, coinKey, "us100-ev615-coin-v1", ev615CoinItem, ev615JarCosts[jarIdx])
				if cerr != nil {
					return nil, true, cerr
				}
				if !paid {
					return []outboundPacket{
						{"event_615_no_coin", 1, cmdID, protocol.EventCommandRefused(cmdID, 0x12, req.EventID)},
						ev615StatusPacket(st.Ext),
					}, true, nil
				}
				out = append(out, matPkts...)
			}
			pkts, err := grantItem(fmt.Sprintf("ev615_draw:%d", nextSeq), "us100-ev615-jar-v1", eventRewardItem{picked.Template, picked.Count})
			if err != nil {
				return nil, true, err
			}
			out = append(out, pkts...)
			st.Ext.Ev615DrawSeq = nextSeq
			if useFree {
				st.Ext.Ev615FreeUsed = true
			} else {
				st.Ext.Ev615TotalDraws++
			}
			if limited {
				st.Ext.Ev615JarDrawnMask[jarIdx] |= uint32(1) << uint(pickedIdx)
			}
			st.Ext.Ev615JarDrawnMask[0] = 0
			// Auto-claim any newly reached draw-count milestones (5/15/30/45/60), since
			// the live 2022 shop.xui removed the 2021 milestone progress/claim controls.
			if !useFree {
				msPkts, _, msErr := ev615ClaimReachedMilestones(st, grantItem)
				if msErr == nil && len(msPkts) > 0 {
					out = append(out, msPkts...)
				}
			}
			_ = w.saveEventUIState(*st)
			out = append(out,
				outboundPacket{"event_615_ack", 1, cmdID, protocol.EventActionSuccess(req.EventID, [10]uint32{1, jarIdx, picked.Template, picked.Count})},
				ev615StatusPacket(st.Ext),
			)
			return out, true, nil

		case 2: // Claim draw-count milestone rewards [615, 2] -> [2, count, idx0, ...]
			msPkts, claimedIndices, err := ev615ClaimReachedMilestones(st, grantItem)
			if err != nil {
				return nil, true, err
			}
			out = append(out, msPkts...)
			if len(claimedIndices) > 0 {
				_ = w.saveEventUIState(*st)
			}
			var params [10]uint32
			params[0] = 2
			params[1] = uint32(len(claimedIndices))
			for i, idx := range claimedIndices {
				if 2+i >= len(params) {
					break
				}
				params[2+i] = idx
			}
			out = append(out,
				outboundPacket{"event_615_milestone_ack", 1, cmdID, protocol.EventActionSuccess(req.EventID, params)},
				ev615StatusPacket(st.Ext),
			)
			return out, true, nil

		default:
			return []outboundPacket{
				{"event_615_refused", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)},
				ev615StatusPacket(st.Ext),
			}, true, nil
		}

	case uint32(protocol.EventIDEpicDropBuff): // 616
		sub := arg(0)
		switch sub {
		case 1: // Select active buff [616, 1, buffType] (0=none, 1..5=buff slot)
			buffType := arg(1)
			if buffType > 5 || (buffType > 0 && st.Ext.Ev616Counts[buffType] == 0) {
				return []outboundPacket{
					{"event_616_refused", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)},
					ev616StatusPacket(st.Ext),
				}, true, nil
			}
			st.Ext.Ev616ActiveBuff = uint8(buffType)
			_ = w.saveEventUIState(*st)
			return []outboundPacket{
				{"event_616_select_buff_ack", 1, cmdID, protocol.EventActionSuccess(req.EventID, [10]uint32{1, buffType})},
				ev616StatusPacket(st.Ext),
			}, true, nil

		case 2: // Select target epic part set [616, 2, setID]
			setID := arg(1)
			st.Ext.Ev616PartSet = setID
			_ = w.saveEventUIState(*st)
			return []outboundPacket{
				{"event_616_select_set_ack", 1, cmdID, protocol.EventActionSuccess(req.EventID, [10]uint32{2, setID})},
				ev616StatusPacket(st.Ext),
			}, true, nil

		default:
			return []outboundPacket{
				{"event_616_refused", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)},
				ev616StatusPacket(st.Ext),
			}, true, nil
		}

	case uint32(protocol.EventIDDnf17thBirthday): // 878
		idx := arg(0)
		if idx < 17 && !st.Ext.Ev878Claimed[idx] {
			pkts, err := grantItem(fmt.Sprintf("ev878_mission:%d", idx), "us100-ev878-birthday-v1", ev878Rewards[idx])
			if err != nil {
				return nil, true, err
			}
			out = append(out, pkts...)
			st.Ext.Ev878Claimed[idx] = true
			if st.Ext.Ev878Progress[idx] < ev878MissionGoals[idx] {
				st.Ext.Ev878Progress[idx] = ev878MissionGoals[idx]
			}
			_ = w.saveEventUIState(*st)
		}
		out = append(out,
			outboundPacket{"event_878_ack", 1, cmdID, protocol.EventActionSuccess(req.EventID, [10]uint32{idx, arg(1)})},
			outboundPacket{"event_878_17th_birthday_status", 0, protocol.NotiEv878Birthday17th, protocol.Ev878Birthday17thStatus(1, st.Ext.Ev878Progress, st.Ext.Ev878Claimed)},
		)
		return out, true, nil

	case uint32(protocol.EventIDJobSupport): // 852
		idx := arg(0)
		if int(idx) < len(ev852NodeRewards) && st.Ext.Ev852Purchased[idx] == 0 {
			pkts, err := grantItem(fmt.Sprintf("ev852_node:%d", idx), "us100-ev852-support-v1", ev852NodeRewards[idx])
			if err != nil {
				return nil, true, err
			}
			out = append(out, pkts...)
			st.Ext.Ev852Purchased[idx] = 1
			_ = w.saveEventUIState(*st)
		}
		return append(out, outboundPacket{"event_852_ack", 1, cmdID, protocol.EventActionSuccess(req.EventID, [10]uint32{idx, arg(1)})}), true, nil

	case protocol.EventIDAradPass: // 516
		if pkts, handled, selErr := w.applyAradRoyalSelection(st, cmdID, plaintext); handled {
			return pkts, true, selErr
		}
		if buyCount, err := protocol.DecodeAradPassMileageBuy(cmdID, plaintext); err == nil {
			maxUnits := ev516BuyableMileageXP(st.Ext.Ev516XP) / protocol.AradPassMileageXPPerUnit
			if buyCount == 0 || buyCount > maxUnits {
				return nil, true, fmt.Errorf("arad pass mileage exp purchase exceeds remaining cap (%d > %d)", buyCount, maxUnits)
			}
			cost := int64(buyCount) * int64(protocol.AradPassMileageCostPerUnit)
			prevMileage, nextMileage, serr := w.characters.Store.SpendAccountMileage(ctx, w.account, cost)
			if serr != nil {
				return nil, true, serr
			}
			st.Ext.Ev516XP += buyCount * protocol.AradPassMileageXPPerUnit
			if st.Ext.Ev516XP > protocol.AradPassMaxXP {
				st.Ext.Ev516XP = protocol.AradPassMaxXP
			}
			_ = w.saveEventUIState(*st)
			w.lastSyncedMileage = nextMileage
			daily := w.dailyMileage(ctx, now)
			return []outboundPacket{
				{"event_516_mileage_buy_ack", 1, cmdID, protocol.EventActionSuccess(req.EventID, [10]uint32{3, buyCount})},
				{"event_516_mileage_spent", 0, protocol.NotiMileageUpdate, protocol.MileageUpdate(protocol.MileageReasonShop, clampU32(prevMileage), clampU32(nextMileage), daily)},
				ev516StatusPacket(st.Ext),
			}, true, nil
		}
		if act, err := protocol.DecodeAradPassUIAction(cmdID, plaintext); err == nil &&
			cmdID == protocol.CmdEventQuery && (act.Action == 5 || act.Action == 6) {
			cnt := ev516EffectiveRentalCount(st.Ext)
			wantAction := (cnt == 0 && act.Action == 6) || (cnt == 1 && act.Action == 5)
			if ev516EffectiveTier(st.Ext) >= 2 && wantAction {
				nextCnt := cnt + 1
				for i, item := range ev516RoyalRentalRewards {
					pkts, gerr := grantItem(fmt.Sprintf("ev516_rental:%d:%d", nextCnt, i), "us100-ev516-rental-v1", item)
					if gerr != nil {
						return nil, true, gerr
					}
					out = append(out, pkts...)
				}
				st.Ext.Ev516RentalCount = nextCnt
				if nextCnt >= 2 {
					st.Ext.Ev516RentalClaimed = true
				}
				_ = w.saveEventUIState(*st)
			}
			out = append(out,
				outboundPacket{"event_516_rental_ack", 1, cmdID, protocol.EventActionSuccess(req.EventID, [10]uint32{act.Action, 0})},
				ev516StatusPacket(st.Ext),
				ev516AuxPacket(st.Ext),
			)
			return out, true, nil
		}
		isDailyClaim := cmdID == protocol.CmdEventAction && arg(0) == 3
		dailyIdx := arg(1)
		dailyAct := arg(0)
		if act, err := protocol.DecodeAradPassUIAction(cmdID, plaintext); err == nil &&
			cmdID == protocol.CmdEventAction && act.Action == 3 {
			isDailyClaim = true
			dailyAct = act.Action
			dailyIdx = act.Index
		}
		if isDailyClaim {
			if !st.Ext.Ev516DailyClaimed {
				pkts, gerr := grantItem(fmt.Sprintf("ev516_daily:%s", day), "us100-ev516-daily-v1", eventRewardItem{10338250, 1})
				if gerr != nil {
					return nil, true, gerr
				}
				out = append(out, pkts...)
				st.Ext.Ev516DailyDay = day
				st.Ext.Ev516DailyClaimed = true
				_ = w.saveEventUIState(*st)
			}
			out = append(out,
				outboundPacket{"event_516_daily_ack", 1, cmdID, protocol.EventActionSuccess(req.EventID, [10]uint32{dailyAct, dailyIdx})},
				ev516StatusPacket(st.Ext),
				ev516AuxPacket(st.Ext),
			)
			return out, true, nil
		}
		if intent, err := protocol.DecodeAradPassClaimIntent(cmdID, plaintext); err == nil {
			lv := ev516Level(st.Ext.Ev516XP)
			claimTrack := func(track uint32, targetLv uint32) error {
				switch track {
				case 0:
					for slot := uint32(1); slot <= 25; slot++ {
						reqLv := (slot-1)*2 + 1
						if (targetLv == 0 || reqLv == targetLv) && uint32(lv) >= reqLv && (st.Ext.Ev516FreeMask&(uint64(1)<<slot)) == 0 {
							pkts, err := grantItem(fmt.Sprintf("ev516_claim:0:%d", slot), "us100-ev516-reward-v1", ev516FreeRewards[slot-1])
							if err != nil {
								return err
							}
							out = append(out, pkts...)
							st.Ext.Ev516FreeMask |= uint64(1) << slot
						}
					}
				case 1:
					if ev516EffectiveTier(st.Ext) < 1 {
						return nil
					}
					for slot := uint32(1); slot <= 25; slot++ {
						reqLv := slot * 2
						if (targetLv == 0 || reqLv == targetLv) && uint32(lv) >= reqLv && (st.Ext.Ev516PlusMask&(uint64(1)<<slot)) == 0 {
							pkts, err := grantItem(fmt.Sprintf("ev516_claim:1:%d", slot), "us100-ev516-reward-v1", ev516PlusRewards[slot-1])
							if err != nil {
								return err
							}
							out = append(out, pkts...)
							st.Ext.Ev516PlusMask |= uint64(1) << slot
						}
					}
				case 2:
					if ev516EffectiveTier(st.Ext) < 2 {
						return nil
					}
					for slot := uint32(1); slot <= 5; slot++ {
						reqLv := slot * 10
						if (targetLv == 0 || reqLv == targetLv) && uint32(lv) >= reqLv && (st.Ext.Ev516RoyalMask&(uint64(1)<<slot)) == 0 {
							pkts, err := grantItem(fmt.Sprintf("ev516_claim:2:%d", slot), "us100-ev516-reward-v1", ev516RoyalRewards[slot-1])
							if err != nil {
								return err
							}
							out = append(out, pkts...)
							st.Ext.Ev516RoyalMask |= uint64(1) << slot
						}
					}
				}
				return nil
			}
			if err := claimTrack(intent.Track, intent.Level); err != nil {
				return nil, true, err
			}
			_ = w.saveEventUIState(*st)
			out = append(out,
				outboundPacket{"event_516_claim_ack", 1, cmdID, protocol.EventActionSuccess(req.EventID, [10]uint32{intent.Track, intent.Level})},
				ev516StatusPacket(st.Ext),
			)
			return out, true, nil
		}
		return []outboundPacket{
			{"event_516_ack", 1, cmdID, protocol.EventActionSuccess(req.EventID, [10]uint32{arg(0), arg(1)})},
			ev516StatusPacket(st.Ext),
			ev516AuxPacket(st.Ext),
		}, true, nil

	case protocol.EventIDNewCharacterPass: // 802
		if pkts, handled := w.applyBlitzCharacterSelection(st, cmdID, plaintext); handled {
			return pkts, true, nil
		}
		if weekly, id, err := protocol.DecodeBlitzMissionEXPClaim(cmdID, plaintext); err == nil {
			if !weekly {
				for i, mid := range []uint32{1, 2, 5} {
					if mid == id && !st.Ext.Ev802DailyClaim[i] {
						st.Ext.Ev802DailyClaim[i] = true
						st.Ext.Ev802XP += 100
					}
				}
			} else {
				weeklyIDs := [5]uint32{1, 4, 5, 6, 7}
				weeklyXPs := [5]uint32{2000, 700, 700, 700, 700}
				for i, mid := range weeklyIDs {
					if mid == id && !st.Ext.Ev802WeeklyClaim[i] {
						st.Ext.Ev802WeeklyClaim[i] = true
						st.Ext.Ev802XP += weeklyXPs[i]
					}
				}
			}
			if st.Ext.Ev802XP > 20700 {
				st.Ext.Ev802XP = 20700
			}
			_ = w.saveEventUIState(*st)
			return []outboundPacket{
				{"event_802_mission_ack", 1, cmdID, protocol.EventActionSuccess(req.EventID, [10]uint32{4, id})},
				ev802StatusPacket(st.Ext),
			}, true, nil
		}
		if track, level, err := protocol.DecodeBlitzLevelClaim(cmdID, plaintext); err == nil {
			lv := ev802Level(st.Ext.Ev802XP)
			for slot := uint32(1); slot <= 40; slot++ {
				if (level == 0 || slot == level) && uint32(lv) >= slot {
					if track == 0 && (st.Ext.Ev802FreeMask&(uint64(1)<<slot)) == 0 {
						pkts, err := grantItem(fmt.Sprintf("ev802_claim:0:%d", slot), "us100-ev802-reward-v1", eventRewardItem{ev802FreeRewards[slot-1], 1})
						if err != nil {
							return nil, true, err
						}
						out = append(out, pkts...)
						st.Ext.Ev802FreeMask |= uint64(1) << slot
					} else if track == 1 && ev802EffectivePaid(st.Ext) && (st.Ext.Ev802PaidMask&(uint64(1)<<slot)) == 0 {
						pkts, err := grantItem(fmt.Sprintf("ev802_claim:1:%d", slot), "us100-ev802-reward-v1", eventRewardItem{ev802PaidRewards[slot-1], 1})
						if err != nil {
							return nil, true, err
						}
						out = append(out, pkts...)
						st.Ext.Ev802PaidMask |= uint64(1) << slot
					}
				}
			}
			_ = w.saveEventUIState(*st)
			out = append(out,
				outboundPacket{"event_802_claim_ack", 1, cmdID, protocol.EventActionSuccess(req.EventID, [10]uint32{track, level})},
				ev802StatusPacket(st.Ext),
			)
			return out, true, nil
		}
		return []outboundPacket{
			{"event_802_ack", 1, cmdID, protocol.EventActionSuccess(req.EventID, [10]uint32{arg(0), arg(1)})},
			ev802StatusPacket(st.Ext),
		}, true, nil

	case uint32(protocol.EventIDNewbieParty): // 502
		missionIdx := arg(0)
		switch missionIdx {
		case 0:
			if st.Ext.Ev502LoginDays >= ev502LoginTarget && !st.Ext.Ev502LoginClaimed {
				pkts, err := grantItem(fmt.Sprintf("ev502_weekly_login:%s", st.Ext.Ev502WeekKey), "us100-ev502-weekly-v1", eventRewardItem{ev502WeeklyRewardItem, 1})
				if err != nil {
					return nil, true, err
				}
				out = append(out, pkts...)
				st.Ext.Ev502LoginClaimed = true
			}
		case 1:
			if st.Ext.Ev502DungeonClears >= ev502DungeonTarget && !st.Ext.Ev502DungeonClaimed {
				pkts, err := grantItem(fmt.Sprintf("ev502_weekly_dungeon:%s", st.Ext.Ev502WeekKey), "us100-ev502-weekly-v1", eventRewardItem{ev502WeeklyRewardItem, 1})
				if err != nil {
					return nil, true, err
				}
				out = append(out, pkts...)
				st.Ext.Ev502DungeonClaimed = true
			}
		}
		_ = w.saveEventUIState(*st)
		out = append([]outboundPacket{
			{"event_502_ack", 1, cmdID, protocol.EventActionSuccess(req.EventID, [10]uint32{missionIdx})},
			ev502StatusPacket(st.Ext),
		}, out...)
		return out, true, nil
	}

	return nil, false, nil
}
