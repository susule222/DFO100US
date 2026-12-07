package main

import (
	"context"
	"crypto/rand"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"time"
)

type extendedEventState struct {
	// Event 511: 16th Anniversary Music Festival
	Ev511BuffID     int16  `json:"ev511_buff_id,omitempty"`
	Ev511Score      int16  `json:"ev511_score,omitempty"`
	Ev511Gauge      uint32 `json:"ev511_gauge,omitempty"`
	Ev511RewardMask uint32 `json:"ev511_reward_mask,omitempty"`

	// Event 514: Valentine & White Day (Sweet Machine)
	Ev514LastDay     string `json:"ev514_last_day,omitempty"`
	Ev514DailyDraws  uint16 `json:"ev514_daily_draws,omitempty"`
	Ev514Points      uint16 `json:"ev514_points,omitempty"`
	Ev514DungeonProg byte   `json:"ev514_dungeon_prog,omitempty"`
	Ev514AccumMask   uint8  `json:"ev514_accum_mask,omitempty"`

	// Event 518: Himan Stella New Song Growth Roadmap
	Ev518Purchased [32]uint32 `json:"ev518_purchased,omitempty"`

	// Event 519: Present for Mintai
	Ev519Progress [9]uint32 `json:"ev519_progress,omitempty"`
	Ev519Made     [9]uint32 `json:"ev519_made,omitempty"`

	// Event 599: Attendance War
	Ev599LastDay        string `json:"ev599_last_day,omitempty"`
	Ev599OnlineSec      uint32 `json:"ev599_online_sec,omitempty"`
	Ev599ClaimedDaily   bool   `json:"ev599_claimed_daily,omitempty"`
	Ev599ClaimedWeekday bool   `json:"ev599_claimed_weekday,omitempty"`

	// Event 615: Danjin's Wandering Jar Shop
	Ev615LastDay       string    `json:"ev615_last_day,omitempty"`
	Ev615TotalDraws    uint32    `json:"ev615_total_draws,omitempty"`
	Ev615JarCounts     [3]uint32 `json:"ev615_jar_counts,omitempty"`
	Ev615FreeUsed      bool      `json:"ev615_free_used,omitempty"`
	Ev615MilestoneMask uint8     `json:"ev615_milestone_mask,omitempty"`

	// Event 878: 17th Birthday Special Mission
	Ev878Progress [20]uint32 `json:"ev878_progress,omitempty"`
	Ev878Claimed  [20]bool   `json:"ev878_claimed,omitempty"`

	// Event 852: Job Support Roadmap
	Ev852Purchased [32]uint32 `json:"ev852_purchased,omitempty"`

	// Event 516: New Arad Pass
	Ev516XP            uint32    `json:"ev516_xp,omitempty"`
	Ev516RoyalSelector uint32    `json:"ev516_royal_selector,omitempty"`
	Ev516RoyalSelected bool      `json:"ev516_royal_selected,omitempty"`
	Ev516FreeMask      uint64    `json:"ev516_free_mask,omitempty"`
	Ev516PlusMask      uint64    `json:"ev516_plus_mask,omitempty"`
	Ev516RoyalMask     uint64    `json:"ev516_royal_mask,omitempty"`
	Ev516MissionCounts [8]uint16 `json:"ev516_mission_counts,omitempty"`

	// Event 802: New Character / Blitz Pass
	Ev802XP           uint32     `json:"ev802_xp,omitempty"`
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
	Ev620ClaimedWeekKey string `json:"ev620_claimed_week_key,omitempty"`
}

const (
	ev599DailyTargetSec   uint32 = 1800
	ev599WeekdayTargetSec uint32 = 3600
	ev620WeeklyTargetSec  uint32 = 7200
)

var (
	// Event 514 (ValentineAndWhiteDay.evt): 8 lottery rewards & 8 cumulative rewards (6 pts each)
	ev514LotteryPool = []uint32{50062056, 50062057, 50062058, 50062059, 50062060, 50062061, 50062062, 50062063}
	ev514AccumRewards = []uint32{50062077, 50062078, 50062079, 50062080, 50062081, 50062082, 50062084, 50062083}

	// Event 518 (HimanStellaNewSong.evt): nodes 0..31 -> reward item + count
	ev518NodeRewards = [32]eventRewardItem{
		{10335742, 1}, {10335301, 1}, {10335312, 1}, {10335308, 30},
		{10335326, 1}, {10335311, 1}, {10335302, 1}, {10335303, 1},
		{10335310, 10}, {10335320, 1}, {10335322, 1}, {10335303, 1},
		{10335319, 3}, {10335321, 1}, {10335309, 5}, {10335307, 1},
		{10335309, 5}, {10335303, 1}, {10335323, 1}, {10335313, 1},
		{10335313, 1}, {10335314, 1}, {10335303, 1}, {10335304, 3},
		{10335305, 5}, {10335306, 1}, {10335303, 1}, {10335312, 1},
		{10335307, 1}, {10335316, 1}, {10335313, 1}, {10335318, 1},
	}

	// Event 519 (PresentForMintai.evt): goods 0..8 -> final milestone reward
	ev519GoodsRewards = [9]eventRewardItem{
		{50009382, 1}, {50009384, 1}, {50009385, 1}, {50009389, 1},
		{50009388, 1}, {50009382, 1}, {50009388, 1}, {50009386, 1},
		{50009447, 1},
	}

	// Event 599 (AttendanceWarEvent.evt): weekday index 0=Sun..6=Sat -> reward template
	ev599DailyReward     = eventRewardItem{Template: 10331880, Count: 1}
	ev599WeekdayRewards  = [7]uint32{10331884, 10331885, 10331886, 10331887, 10331881, 10331882, 10331883}

	// Event 615 (JarShopEvent.evt): coin + pools + draw count milestones (5/15/30)
	ev615CoinItem     uint32 = 50061226
	ev615JarPools            = [4][]eventRewardItem{
		{{50061270, 1}, {50061234, 1}, {50061269, 1}, {50061273, 1}, {50061274, 1}, {50061252, 3}},
		{{50061234, 1}, {50061235, 1}, {50061240, 1}, {50061236, 1}, {50061290, 1}, {50061246, 1}},
		{{50061234, 1}, {50061237, 1}, {50061243, 1}, {50061252, 5}, {50061255, 1}, {50061253, 1}},
		{{50061234, 1}, {50061238, 1}, {50061261, 1}, {50061263, 1}, {50061265, 1}, {50061267, 1}},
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
	birthday := makeEntry(
		protocol.EventIDDnf17thBirthday, 4,
		"17th Birthday Special Mission", "Special Mission",
		"17th Anniversary Special Mission",
		"Complete birthday missions to claim box rewards.",
		"Includes login, cube, kill, and dungeon clears.",
		"Status: Active on server",
	)
	birthday.Link = "Live/Event/Kor/2022/0804_ThingSSpecialMission/main.xui"

	return []protocol.ActiveEventEntry{
		makeEntry(uint16(protocol.EventIDAradPass), 3,
			"New Arad Pass", "Season Pass",
			"New Arad Pass Season",
			"Clear missions to level up up to Lv.50.",
			"Unlock Free, Plus, and Royal character rewards.",
			"Status: Active on server",
		),
		makeEntry(uint16(protocol.EventIDNewCharacterPass), 3,
			"New Character Pass", "Blitz Pass",
			"New Character Pass",
			"Grow up to Lv.40 by completing daily/weekly missions.",
			"Claim Free and Pass rewards up to Lv.40.",
			"Status: Active on server",
		),
		makeEntry(protocol.EventIDMusicFestival, 4,
			"16th Anniversary Music Festival", "Festival Event",
			"Himan Stella Music Festival",
			"Select festival buffs and build celebration score.",
			"Milestone rewards at 25 / 50 / 75 / 100.",
			"Status: Active on server",
		),
		makeEntry(protocol.EventIDValentineWhiteDay, 4,
			"Valentine & White Day", "Sweet Machine",
			"Sweet Candy Machine",
			"Clear optimal dungeons to earn lottery draws.",
			"Collect sweet points for cumulative emotes & gifts.",
			"Status: Active on server",
		),
		makeEntry(protocol.EventIDHimanStellaNewSong, 3,
			"Himan Stella's New Song", "Growth Roadmap",
			"Himan Stella's New Song Roadmap",
			"Collect Music Notes in dungeons to unlock roadmap nodes.",
			"Claim cosmetics and growth supplies along the path.",
			"Status: Active on server",
		),
		makeEntry(protocol.EventIDPresentForMintai, 4,
			"Present for Mintai", "Gift Crafting",
			"Present for Mintai",
			"Earn Warm Hearts from dungeon clears to craft gifts.",
			"Complete all 8 gifts to unlock Mintai's special gift.",
			"Status: Active on server",
		),
		makeEntry(protocol.EventIDAttendanceWar, 3,
			"Attendance War", "Daily Playtime",
			"Attendance War",
			"Play 30m daily and 60m for weekday bonus gifts.",
			"Click Claim in the event window once ready.",
			"Status: Active on server",
		),
		makeEntry(protocol.EventIDJarShop, 4,
			"Danjin's Wandering Jar Shop", "Jar Event",
			"Danjin's Wandering Jar Shop",
			"1 free Unlimited Jar draw per day + coin draws.",
			"Milestone rewards at 5 / 15 / 30 / 45 / 60 draws.",
			"Status: Active on server",
		),
		makeEntry(protocol.EventIDWeeklyTimeAttendance, 3,
			"Dalbi Weekly Attendance", "Weekly Playtime",
			"Dalbi Weekly Playtime Attendance",
			"Stay online 2 hours each week for weekly rewards.",
			"Resets weekly with 5 total reward stages.",
			"Status: Active on server",
		),
		makeEntry(protocol.EventIDJobSupport, 2,
			"Job Support Roadmap", "Growth Support",
			"Advancement Growth Support",
			"Level up and complete roadmap missions for points.",
			"Unlock support supplies across 28 nodes.",
			"Status: Active on server",
		),
		birthday,
		makeEntry(protocol.EventIDDailyGift, 2,
			"Assault Ready Daily Gift", "Daily Supply",
			"Assault Preparation Daily Supply",
			"Auto-granted daily on login.",
			"Reward: 5x Assault Supply Boxes.",
			"Status: Active on server",
		),
		makeEntry(protocol.EventIDNewFriendHighFive, 2,
			"Newbie Festival: Friend High Five", "Welcome Festival",
			"Newbie & Returnee Festival",
			"Special leveling guide and buddy support perks.",
			"Active across all characters on the server.",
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
	if st.Ext.Ev514LastDay != day {
		st.Ext.Ev514LastDay = day
		st.Ext.Ev514DailyDraws = 0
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
			Level int `json:"level"`
		}
		if json.Unmarshal(w.role.State, &rs) == nil && rs.Level >= 17 && st.Ext.Ev878Progress[1] == 0 {
			st.Ext.Ev878Progress[1] = 1
		}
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
		ext.Ev620OnlineSec += deltaSec
		if ext.Ev620OnlineSec > ev620WeeklyTargetSec {
			ext.Ev620OnlineSec = ev620WeeklyTargetSec
		}
		changed = true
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

func ev516StatusPacket(ext extendedEventState) outboundPacket {
	var s protocol.AradPassStatus
	s.Prefix[0] = 1
	_ = s.SetLevelProgress(ev516Level(ext.Ev516XP), ext.Ev516XP)
	normalIDs := [8]byte{1, 2, 17, 18, 19, 20, 3, 4}
	for i, id := range normalIDs {
		s.First[i][0] = id
		binary.LittleEndian.PutUint16(s.First[i][1:3], ext.Ev516MissionCounts[i])
	}
	royalIDs := [4]byte{1, 3, 9, 10}
	for i, id := range royalIDs {
		s.Second[i][0] = id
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
	raw := s.Encode()
	return outboundPacket{"event_516_arad_pass_status", 0, protocol.NotiAradPassMain, raw[:]}
}

func ev516AuxPacket(ext extendedEventState) outboundPacket {
	sel := protocol.AradRoyalNoSelector
	if ext.Ev516RoyalSelected {
		sel = ext.Ev516RoyalSelector
	}
	a := protocol.AradPassAux{Callbacks: [2]byte{1, 1}}
	raw := a.WithRoyalSelector(sel)
	return outboundPacket{"event_516_arad_pass_aux", 0, protocol.NotiAradPassExtra, raw[:]}
}

func ev802StatusPacket(ext extendedEventState) outboundPacket {
	var s protocol.NewCharacterPassStatus
	s.Control = 1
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
	step := int16(0)
	if ext.Ev511Score >= 100 {
		step = 2
	} else if ext.Ev511Score >= 70 {
		step = 1
	}
	ready := byte(0)
	if ext.Ev511Score >= 25 {
		ready = 1
	}
	return []outboundPacket{
		{
			"event_511_music_status", 0, protocol.NotiEv511MusicStatus,
			protocol.Ev511MusicFestivalStatus(step, ext.Ev511Score, ext.Ev511Gauge, ready, ext.Ev511BuffID, 1, 0, 0),
		},
		{
			"event_511_music_schedule", 0, protocol.NotiEv511MusicSchedule,
			protocol.Ev511MusicFestivalSchedule(1, 0, 0),
		},
	}
}

func ev514StatusPacket(ext extendedEventState, pendingSeq byte, lastRewards [8]byte) outboundPacket {
	return outboundPacket{
		"event_514_valentine_status", 0, protocol.NotiEv514Valentine,
		protocol.Ev514ValentineStatus(ext.Ev514DailyDraws, ext.Ev514Points, ext.Ev514DungeonProg, pendingSeq, lastRewards, ext.Ev514AccumMask),
	}
}

func ev599StatusPacket(ext extendedEventState) outboundPacket {
	return outboundPacket{
		"event_599_attendance_war_status", 0, protocol.NotiEv599AttendanceWar,
		protocol.Ev599AttendanceWarStatus(ext.Ev599OnlineSec, ext.Ev599OnlineSec, ext.Ev599ClaimedDaily, ext.Ev599ClaimedWeekday, -1),
	}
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
	out = append(out,
		ev514StatusPacket(st.Ext, 0xff, noRewards),
		outboundPacket{"event_518_himan_stella_status", 0, protocol.NotiEv518HimanStella, protocol.Ev518HimanStellaStatus(st.Ext.Ev518Purchased)},
		outboundPacket{"event_519_present_mintai_status", 0, protocol.NotiEv519PresentMintai, protocol.Ev519PresentMintaiStatus(st.Ext.Ev519Progress, st.Ext.Ev519Made)},
		ev599StatusPacket(st.Ext),
		outboundPacket{"event_615_jar_shop_status", 0, protocol.NotiEv615JarShop, protocol.Ev615JarShopStatus(st.Ext.Ev615TotalDraws, st.Ext.Ev615JarCounts, st.Ext.Ev615FreeUsed, st.Ext.Ev615MilestoneMask)},
		outboundPacket{"event_878_17th_birthday_status", 0, protocol.NotiEv878Birthday17th, protocol.Ev878Birthday17thStatus(1, st.Ext.Ev878Progress, st.Ext.Ev878Claimed)},
		ev516StatusPacket(st.Ext),
		ev516AuxPacket(st.Ext),
		ev802StatusPacket(st.Ext),
	)
	return out
}

func (w *worldSession) advanceExtendedEventClear(st *persistedEventUIState) []outboundPacket {
	var out []outboundPacket
	// 511 Music Festival score/gauge
	if st.Ext.Ev511Score < 100 {
		st.Ext.Ev511Score += 10
		if st.Ext.Ev511Score > 100 {
			st.Ext.Ev511Score = 100
		}
		st.Ext.Ev511Gauge = uint32(st.Ext.Ev511Score)
		out = append(out, ev511StatusPackets(st.Ext)...)
	}
	// 514 Valentine: 2 clears -> +1 daily draw (cap 5/day)
	if st.Ext.Ev514DailyDraws < 5 {
		st.Ext.Ev514DungeonProg++
		if st.Ext.Ev514DungeonProg >= 2 {
			st.Ext.Ev514DungeonProg = 0
			st.Ext.Ev514DailyDraws++
		}
		var noRewards [8]byte
		for i := range noRewards {
			noRewards[i] = 0xff
		}
		out = append(out, ev514StatusPacket(st.Ext, 0xff, noRewards))
	}
	// 519 Mintai: +15 progress per clear on slots 0..7
	changed519 := false
	for i := 0; i < 8; i++ {
		if st.Ext.Ev519Progress[i] < 150 {
			st.Ext.Ev519Progress[i] += 15
			if st.Ext.Ev519Progress[i] > 150 {
				st.Ext.Ev519Progress[i] = 150
			}
			changed519 = true
		}
	}
	if changed519 {
		out = append(out, outboundPacket{
			"event_519_present_mintai_status", 0, protocol.NotiEv519PresentMintai,
			protocol.Ev519PresentMintaiStatus(st.Ext.Ev519Progress, st.Ext.Ev519Made),
		})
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
	// 516 Arad Pass (+100 EXP & mission count)
	if st.Ext.Ev516XP < 50000 {
		st.Ext.Ev516XP += 100
		if st.Ext.Ev516XP > 50000 {
			st.Ext.Ev516XP = 50000
		}
		st.Ext.Ev516MissionCounts[0]++
		out = append(out, ev516StatusPacket(st.Ext))
	}
	// 802 Blitz Pass (+100 EXP & daily/weekly dungeon counts)
	if st.Ext.Ev802XP < 20700 {
		st.Ext.Ev802XP += 100
		if st.Ext.Ev802XP > 20700 {
			st.Ext.Ev802XP = 20700
		}
	}
	if st.Ext.Ev802DailyCounts[0] < 2 {
		st.Ext.Ev802DailyCounts[0]++
	}
	if st.Ext.Ev802DailyCounts[2] < 2 {
		st.Ext.Ev802DailyCounts[2]++
	}
	if st.Ext.Ev802WeeklyCounts[1] < 10 {
		st.Ext.Ev802WeeklyCounts[1]++
	}
	out = append(out, ev802StatusPacket(st.Ext))
	return out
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
	seq := byte(0xff)

	switch action {
	case 0: // Draw 1..5 lottery rolls (0x14067c8e1, arg = roll count 1..5)
		count := int(arg)
		if count <= 0 || count > 5 {
			count = 1
		}
		if st.Ext.Ev514DailyDraws == 0 {
			return []outboundPacket{ev514StatusPacket(st.Ext, 0xff, last)}, nil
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
			key := fmt.Sprintf("ev514_lotto:%s:%d:%d", day, st.Ext.Ev514Points, i)
			pkts, gerr := w.grantActivityReward(ctx, key, "us100-ev514-lotto-v1", 0, ev514LotteryPool[slotIdx], 1, 0, day, 0)
			if gerr != nil {
				return nil, gerr
			}
			out = append(out, pkts...)
		}
		seq = byte(count)
		_ = w.saveEventUIState(st)
		out = append(out, ev514StatusPacket(st.Ext, seq, last))
		return out, nil

	case 1: // Claim cumulative point reward (0x14067c7d5, arg = idx 0..7, 6 pts each)
		idx := int(arg)
		if idx < 0 || idx >= len(ev514AccumRewards) {
			return []outboundPacket{ev514StatusPacket(st.Ext, 0xff, last)}, nil
		}
		needPts := uint16((idx + 1) * 6)
		if st.Ext.Ev514Points >= needPts && (st.Ext.Ev514AccumMask&(1<<idx)) == 0 {
			key := fmt.Sprintf("ev514_accum:%d", idx)
			pkts, gerr := w.grantActivityReward(ctx, key, "us100-ev514-accum-v1", 0, ev514AccumRewards[idx], 1, 0, day, 0)
			if gerr != nil {
				return nil, gerr
			}
			out = append(out, pkts...)
			st.Ext.Ev514AccumMask |= 1 << idx
			_ = w.saveEventUIState(st)
		}
		out = append(out, ev514StatusPacket(st.Ext, 0xff, last))
		return out, nil

	default:
		out = append(out, ev514StatusPacket(st.Ext, 0xff, last))
		return out, nil
	}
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
		case 0: // Select festival buff [511, 0, buffID]
			st.Ext.Ev511BuffID = int16(arg(1))
			_ = w.saveEventUIState(*st)
		case 1: // Claim milestone reward (25/50/75/100 -> 50061818 x4)
			for i, thresh := range []int16{25, 50, 75, 100} {
				if st.Ext.Ev511Score >= thresh && (st.Ext.Ev511RewardMask&(1<<i)) == 0 {
					pkts, err := grantItem(fmt.Sprintf("ev511_reward:%d", i), "us100-ev511-reward-v1", eventRewardItem{50061818, 4})
					if err != nil {
						return nil, true, err
					}
					out = append(out, pkts...)
					st.Ext.Ev511RewardMask |= 1 << i
				}
			}
			_ = w.saveEventUIState(*st)
		}
		out = append(out, outboundPacket{"event_511_ack", 1, cmdID, protocol.EventActionSuccess(req.EventID, [10]uint32{sub, arg(1)})})
		out = append(out, ev511StatusPackets(st.Ext)...)
		return out, true, nil

	case uint32(protocol.EventIDHimanStellaNewSong): // 518
		nodeIdx := arg(0)
		if nodeIdx < 32 {
			reward := ev518NodeRewards[nodeIdx]
			pkts, err := grantItem(fmt.Sprintf("ev518_node:%d:%d", nodeIdx, st.Ext.Ev518Purchased[nodeIdx]+1), "us100-ev518-roadmap-v1", reward)
			if err != nil {
				return nil, true, err
			}
			out = append(out, pkts...)
			st.Ext.Ev518Purchased[nodeIdx]++
			_ = w.saveEventUIState(*st)
		}
		out = append(out,
			outboundPacket{"event_518_ack", 1, cmdID, protocol.EventActionSuccess(req.EventID, [10]uint32{nodeIdx, arg(1)})},
			outboundPacket{"event_518_himan_stella_status", 0, protocol.NotiEv518HimanStella, protocol.Ev518HimanStellaStatus(st.Ext.Ev518Purchased)},
		)
		return out, true, nil

	case uint32(protocol.EventIDPresentForMintai): // 519
		slotIdx := arg(0)
		if slotIdx < 9 && st.Ext.Ev519Made[slotIdx] == 0 {
			reward := ev519GoodsRewards[slotIdx]
			pkts, err := grantItem(fmt.Sprintf("ev519_gift:%d", slotIdx), "us100-ev519-mintai-v1", reward)
			if err != nil {
				return nil, true, err
			}
			out = append(out, pkts...)
			st.Ext.Ev519Made[slotIdx] = 1
			if slotIdx < 8 {
				st.Ext.Ev519Progress[slotIdx] = 150
			} else {
				st.Ext.Ev519Progress[8] = 100
			}
			_ = w.saveEventUIState(*st)
		}
		out = append(out,
			outboundPacket{"event_519_ack", 1, cmdID, protocol.EventActionSuccess(req.EventID, [10]uint32{slotIdx, arg(1)})},
			outboundPacket{"event_519_present_mintai_status", 0, protocol.NotiEv519PresentMintai, protocol.Ev519PresentMintaiStatus(st.Ext.Ev519Progress, st.Ext.Ev519Made)},
		)
		return out, true, nil

	case uint32(protocol.EventIDAttendanceWar): // 599
		kind := arg(1)
		if kind == 1 || st.Ext.Ev599OnlineSec >= ev599DailyTargetSec {
			if !st.Ext.Ev599ClaimedDaily && st.Ext.Ev599OnlineSec >= ev599DailyTargetSec {
				pkts, err := grantItem(fmt.Sprintf("ev599_daily:%s", day), "us100-ev599-daily-v1", ev599DailyReward)
				if err != nil {
					return nil, true, err
				}
				out = append(out, pkts...)
				st.Ext.Ev599ClaimedDaily = true
			}
		}
		if (kind == 2 || kind == 0) && !st.Ext.Ev599ClaimedWeekday && st.Ext.Ev599OnlineSec >= ev599WeekdayTargetSec {
			wd := int(now.Weekday())
			pkts, err := grantItem(fmt.Sprintf("ev599_weekday:%s", day), "us100-ev599-weekday-v1", eventRewardItem{ev599WeekdayRewards[wd], 1})
			if err != nil {
				return nil, true, err
			}
			out = append(out, pkts...)
			st.Ext.Ev599ClaimedWeekday = true
		}
		_ = w.saveEventUIState(*st)
		out = append(out,
			outboundPacket{"event_599_ack", 1, cmdID, protocol.EventActionSuccess(req.EventID, [10]uint32{arg(0), kind})},
			ev599StatusPacket(st.Ext),
		)
		return out, true, nil

	case uint32(protocol.EventIDWeeklyTimeAttendance): // 620
		week := st.Ext.Ev620WeekKey
		if st.Ext.Ev620OnlineSec >= ev620WeeklyTargetSec &&
			st.Ext.Ev620ClaimedWeekKey != week &&
			int(st.Ext.Ev620ClaimedWeeks) < len(ev620WeeklyRewards) {
			stage := int(st.Ext.Ev620ClaimedWeeks)
			pkts, err := grantItem(
				fmt.Sprintf("ev620_week:%s:%d", week, stage),
				"us100-ev620-weekly-v1",
				eventRewardItem{Template: ev620WeeklyRewards[stage], Count: 1},
			)
			if err != nil {
				return nil, true, err
			}
			out = append(out, pkts...)
			st.Ext.Ev620ClaimedWeeks++
			st.Ext.Ev620ClaimedWeekKey = week
			_ = w.saveEventUIState(*st)
		}
		out = append(out, outboundPacket{
			"event_620_ack", 1, cmdID,
			protocol.EventActionSuccess(req.EventID, [10]uint32{uint32(st.Ext.Ev620ClaimedWeeks), arg(1)}),
		})
		return out, true, nil

	case uint32(protocol.EventIDJarShop): // 615
		jarIdx := arg(1)
		if jarIdx == 0 {
			jarIdx = 1
		}
		if jarIdx > 4 {
			jarIdx = 1
		}
		useFree := jarIdx == 1 && !st.Ext.Ev615FreeUsed
		if !useFree {
			coinKey := fmt.Sprintf("ev615_coin:%d", st.Ext.Ev615TotalDraws+1)
			matPkts, paid, cerr := w.consumeBagMaterial(ctx, coinKey, "us100-ev615-coin-v1", ev615CoinItem, 1)
			if cerr != nil {
				return nil, true, cerr
			}
			if !paid {
				return []outboundPacket{
					{"event_615_no_coin", 1, cmdID, protocol.EventActionRefused(0x12, req.EventID)},
					{"event_615_jar_shop_status", 0, protocol.NotiEv615JarShop, protocol.Ev615JarShopStatus(st.Ext.Ev615TotalDraws, st.Ext.Ev615JarCounts, st.Ext.Ev615FreeUsed, st.Ext.Ev615MilestoneMask)},
				}, true, nil
			}
			out = append(out, matPkts...)
		} else {
			st.Ext.Ev615FreeUsed = true
		}
		pool := ev615JarPools[jarIdx-1]
		var rb [1]byte
		_, _ = rand.Read(rb[:])
		picked := pool[int(rb[0])%len(pool)]
		st.Ext.Ev615TotalDraws++
		if jarIdx >= 2 && jarIdx <= 4 {
			st.Ext.Ev615JarCounts[jarIdx-2]++
		}
		pkts, err := grantItem(fmt.Sprintf("ev615_draw:%d", st.Ext.Ev615TotalDraws), "us100-ev615-jar-v1", picked)
		if err != nil {
			return nil, true, err
		}
		out = append(out, pkts...)
		for i, reqCnt := range ev615MilestoneCounts {
			if st.Ext.Ev615TotalDraws >= reqCnt && (st.Ext.Ev615MilestoneMask&(1<<i)) == 0 {
				msPkts, err := grantItem(fmt.Sprintf("ev615_ms:%d", i), "us100-ev615-ms-v1", eventRewardItem{ev615MilestoneRewards[i], 1})
				if err != nil {
					return nil, true, err
				}
				out = append(out, msPkts...)
				st.Ext.Ev615MilestoneMask |= 1 << i
			}
		}
		_ = w.saveEventUIState(*st)
		out = append(out,
			outboundPacket{"event_615_ack", 1, cmdID, protocol.EventActionSuccess(req.EventID, [10]uint32{arg(0), jarIdx, picked.Template, picked.Count})},
			outboundPacket{"event_615_jar_shop_status", 0, protocol.NotiEv615JarShop, protocol.Ev615JarShopStatus(st.Ext.Ev615TotalDraws, st.Ext.Ev615JarCounts, st.Ext.Ev615FreeUsed, st.Ext.Ev615MilestoneMask)},
		)
		return out, true, nil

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
		if sel, err := protocol.DecodeAradRoyalSelection(cmdID, plaintext); err == nil {
			st.Ext.Ev516RoyalSelector = sel
			st.Ext.Ev516RoyalSelected = true
			_ = w.saveEventUIState(*st)
			return []outboundPacket{
				{"event_516_royal_select_ack", 1, cmdID, protocol.EventActionSuccess(req.EventID, [10]uint32{1, sel})},
				ev516AuxPacket(st.Ext),
			}, true, nil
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
					for slot := uint32(1); slot <= 5; slot++ {
						reqLv := slot * 10
						if uint32(lv) >= reqLv && (st.Ext.Ev516RoyalMask&(uint64(1)<<slot)) == 0 {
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
		if sel, err := protocol.DecodeBlitzCharacterSelection(cmdID, plaintext); err == nil {
			st.Ext.Ev802SelectedNode = sel
			st.Ext.Ev802RoleSelected = true
			_ = w.saveEventUIState(*st)
			return []outboundPacket{
				{"event_802_select_ack", 1, cmdID, protocol.EventActionSuccess(req.EventID, [10]uint32{1, sel})},
				ev802StatusPacket(st.Ext),
			}, true, nil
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
					} else if track == 1 && (st.Ext.Ev802PaidMask&(uint64(1)<<slot)) == 0 {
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
	}

	return nil, false, nil
}
