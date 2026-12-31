package main

import (
	"context"
	"crypto/rand"
	"dfolan/internal/db100"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math/bits"
	"sort"
	"time"
)

const (
	eventIDMiningMission uint16 = 388 // Companion mission manager required by Event 512 (Dungeon Mining)
	eventUIStateTable           = "event_ui_state"
	eventUIStateVersion         = 2 // Step-by-step progression schema (no pre-filled shortcuts)

	ev520Target5M  uint32 = 300
	ev520Target10M uint32 = 600
	ev388OnlineMax uint16 = 1800
	ev619OnlineMax uint32 = 3600
	ev619ClearSec  uint32 = 300 // PVF [proper dungeon time bonus] 300
)

// persistedEventUIState stores account-scoped interactive state for all US100
// event windows so real step-by-step progress and claims survive relog & restarts.
type persistedEventUIState struct {
	StateVersion int `json:"state_version"`

	// Event 520: Reverse Hot Time (5M=300s / 10M=600s real online timer)
	Ev520AccumSec uint32 `json:"ev520_accum_sec"`
	Ev520Claimed1 bool   `json:"ev520_claimed1"`
	Ev520Claimed2 bool   `json:"ev520_claimed2"`

	// Event 512 + 388: Dungeon Mining (weekly missions -> pickaxes -> sequential mining)
	Ev512Initialized    bool      `json:"ev512_initialized"`
	Ev512Pickaxes       uint32    `json:"ev512_pickaxes"`
	Ev512Stages         [4]uint32 `json:"ev512_stages"`
	Ev512MiningSerial   uint32    `json:"ev512_mining_serial,omitempty"`
	Ev388WeekKey        string    `json:"ev388_week_key,omitempty"`
	Ev388LastLoginDay   string    `json:"ev388_last_login_day,omitempty"`
	Ev388LoginDays      uint16    `json:"ev388_login_days"`
	Ev388OnlineSec      uint16    `json:"ev388_online_sec"`
	Ev388OnlineRewarded bool      `json:"ev388_online_rewarded,omitempty"`
	Ev388DungeonClear   uint16    `json:"ev388_dungeon_clear"`
	Ev388RaidClear      uint16    `json:"ev388_raid_clear"`

	// Event 515: Everyday Connect Attendance (1 check-in per calendar day)
	Ev515LastCheckDay string `json:"ev515_last_check_day"`
	Ev515Days         byte   `json:"ev515_days"`
	Ev515DailyMask    uint32 `json:"ev515_daily_mask"`
	Ev515AccumMask    uint32 `json:"ev515_accum_mask"`

	// Event 619: Time Guide Stone Daily Check (3600s daily online or +300s/clear)
	Ev619LastDay    string `json:"ev619_last_day"`
	Ev619OnlineSec  uint32 `json:"ev619_online_sec"`
	Ev619PickedMask uint32 `json:"ev619_picked_mask"`
	Ev619ClaimedDay bool   `json:"ev619_claimed_day"`
	Ev619TotalDays  byte   `json:"ev619_total_days"`
	Ev619BonusMask  byte   `json:"ev619_bonus_mask"`

	// Event 614: Melody for Adventurers (4 weekly missions -> cumulative 4/8/12/16)
	Ev614WeekKey      string  `json:"ev614_week_key"`
	Ev614LastLoginDay string  `json:"ev614_last_login_day,omitempty"`
	Ev614Progress     [4]byte `json:"ev614_progress"`
	Ev614Claimed      [4]byte `json:"ev614_claimed"`
	Ev614TotalCleared byte    `json:"ev614_total_cleared"`
	Ev614LineMask     byte    `json:"ev614_line_mask"`

	// Event 602: Ria's Special Cube Lab II (charge 100% -> up to 3 searches/day -> save -> transfer 1/week)
	Ev602WeekKey         string `json:"ev602_week_key"`
	Ev602LastDay         string `json:"ev602_last_day,omitempty"`
	Ev602Energy          uint32 `json:"ev602_energy"`
	Ev602SearchesUsed    byte   `json:"ev602_searches_used"`
	Ev602PendingIdx      int32  `json:"ev602_pending_idx"`
	Ev602SavedIdx        int32  `json:"ev602_saved_idx"`
	Ev602SavedItem       uint32 `json:"ev602_saved_item"`
	Ev602PickedIndices   []byte `json:"ev602_picked_indices,omitempty"`
	Ev602Transferred     bool   `json:"ev602_transferred"`
	Ev602TransferredMask uint32 `json:"ev602_transferred_mask,omitempty"`
	Ev602Contributions   uint32 `json:"ev602_contributions"`
	Ev602MilestoneMask   uint32 `json:"ev602_milestone_mask"`

	// Event 367: Time Attendance (1 claim per calendar day, 7-day rotating rewards)
	Ev367LastClaimDay string `json:"ev367_last_claim_day"`
	Ev367ClaimCount   uint32 `json:"ev367_claim_count,omitempty"`

	// Event 500: Forge of Souls / Anvil of Souls (UpgradableStoneEventScript.evt)
	Ev500Initialized   bool                         `json:"ev500_initialized,omitempty"`
	Ev500AccumCount    uint32                       `json:"ev500_accum_count,omitempty"`
	Ev500Slots         [3]protocol.Ev500SlotState   `json:"ev500_slots,omitempty"`
	Ev500RewardMask    uint32                       `json:"ev500_reward_mask,omitempty"`
	Ev500DailyClaimDay string                       `json:"ev500_daily_claim_day,omitempty"`
	Ev500Resonance     protocol.Ev500ResonanceState `json:"ev500_resonance,omitempty"`

	// Event 392: Daily DFO Planner / Daily Select Mission (event/dailyselectmissionevent.evt)
	Ev392LastDay         string  `json:"ev392_last_day,omitempty"`
	Ev392SelectedMission byte    `json:"ev392_selected_mission,omitempty"` // 0=unselected, 1..4
	Ev392Progress        byte    `json:"ev392_progress,omitempty"`         // today's selected mission progress
	Ev392DailyClaimed    bool    `json:"ev392_daily_claimed,omitempty"`
	Ev392StepCompleted   [4]byte `json:"ev392_step_completed,omitempty"` // cumulative completions per mission 1..4
	Ev392StepClaimed     [4]byte `json:"ev392_step_claimed,omitempty"`   // repeatable bonus claims 0..2 per mission 1..4

	// Event 4189: Neo Capsule Machine (Live/Else/Univ/2023/0221_Neo_Machine/Neo_Machine.cos)
	Ev4189DrawnMask  uint64 `json:"ev4189_drawn_mask,omitempty"`  // bit i (0..49) = slot i drawn
	Ev4189TotalDraws uint32 `json:"ev4189_total_draws,omitempty"` // monotonic draw counter for idempotent keys
	Ev4189ResetCount uint32 `json:"ev4189_reset_count,omitempty"` // monotonic reset counter

	// Extended US100 list/event.lst events (511/514/516/518/519/599/615/620/802/852/878)
	Ext extendedEventState `json:"ext,omitempty"`
}

type ev4189PoolEntry struct {
	Rarity   uint32
	Template uint32
	Count    uint32
	Weight   uint32
}

type eventRewardItem struct {
	Template uint32
	Count    uint32
}

type ev602PoolEntry struct {
	Item   uint32
	Weight uint32
}

type ev602BonusReward struct {
	ReqCount uint32
	Reward   eventRewardItem
}

// Exact PVF reward & threshold tables extracted from US100 Script.pvf .evt files.
var (
	// Event 520 (ReverseHotTime / foolsdayhottimewindow.xui): 0-indexed slots
	// verified at 0x1404d4e71..0x1404d4f12 -> 0x1404216b0 (0 = 5M, 1 = 10M).
	ev520Rewards = map[uint32]eventRewardItem{
		0: {Template: 10333092, Count: 1},
		1: {Template: 10333113, Count: 1},
	}

	// Event 512 (WelcomeMiningEvent.evt [mining reward info]: stage*10 + node)
	ev512Rewards = map[uint32]eventRewardItem{
		0:  {50007754, 1},
		1:  {50081863, 10},
		2:  {50007756, 1},
		3:  {50007759, 1},
		10: {50007759, 1},
		11: {50007757, 1},
		12: {50007755, 1},
		13: {50007758, 1},
		20: {50007754, 1},
		21: {50081863, 20},
		22: {50007759, 1},
		23: {50007760, 1},
		30: {50007757, 1},
		31: {50007759, 1},
		32: {50007755, 1},
		33: {50007761, 1},
		34: {50007770, 1},
	}

	// Event 515 (EveryDayConnectEvent.evt [daily attendance reward])
	ev515DailyRewards = map[uint32]eventRewardItem{
		1: {50007815, 1}, 2: {50007816, 1}, 3: {50007828, 1}, 4: {50007829, 2},
		5: {50007818, 1}, 6: {50007815, 1}, 7: {50007821, 1}, 8: {50007822, 2},
		9: {50007818, 1}, 10: {50007815, 1}, 11: {50007829, 2}, 12: {50007828, 1},
		13: {50007816, 1}, 14: {50007824, 1}, 15: {50007817, 1}, 16: {50007815, 1},
		17: {50007820, 1}, 18: {50007829, 2}, 19: {50007815, 1}, 20: {50007818, 1},
		21: {50007821, 1}, 22: {50007815, 1}, 23: {50007822, 2}, 24: {50007816, 1},
		25: {50007829, 2}, 26: {50007826, 2}, 27: {50007815, 1}, 28: {50007823, 1},
	}
	ev515NewbieBonusDays = map[uint32]bool{
		1: true, 6: true, 10: true, 16: true, 19: true, 22: true, 27: true,
	}
	ev515AccumRewards = map[uint32]eventRewardItem{
		5:  {50007832, 1},
		15: {50007833, 1},
		25: {50007834, 1},
	}

	// Event 619 (TimeAttendanceRandomPickEvent.evt)
	ev619DailyPool = []eventRewardItem{
		{10326700, 1}, {10326704, 1}, {10326702, 1}, {10326706, 1},
		{10326701, 1}, {10326703, 1}, {10326705, 1},
	}
	ev619BonusThresholds = [2]byte{5, 10}
	ev619BonusRewards    = []eventRewardItem{
		{10326707, 1}, // 5 cumulative claims
		{10326709, 1}, // 10 cumulative claims
	}

	// Event 614 (WeeklyMissionEvent.evt)
	ev614MissionTargets = [4]byte{3, 1, 200, 20}
	ev614MissionRewards = []eventRewardItem{
		{50081692, 1}, {50081693, 1}, {50081694, 1}, {50081695, 1},
	}
	ev614LineTargets = [4]byte{4, 8, 12, 16}
	ev614LineRewards = []eventRewardItem{
		{50081688, 1}, {50081689, 1}, {50081690, 1}, {50081691, 1},
	}

	// Event 602 (live/event/kor/2021/0902_lialab2/pickandkeepevent.evt)
	ev602CubePool = []ev602PoolEntry{
		{50081632, 4000}, {50081636, 4000}, {50081640, 4000}, {50081644, 3500}, {50081652, 3500}, {50081648, 4000},
		{50081633, 3500}, {50081637, 4000}, {50081641, 4000}, {50081645, 2250}, {50081653, 2250}, {50081649, 4000},
		{50081634, 2250}, {50081638, 3500}, {50081642, 3500}, {50081646, 2000}, {50081654, 2050}, {50081650, 3500},
		{50081635, 2000}, {50081639, 2200}, {50081643, 2250}, {50081647, 900}, {50081655, 800}, {50081651, 2200},
		{50081656, 3500}, {50081660, 3500}, {50081664, 3500}, {50081668, 3500}, {50081672, 2250}, {50081676, 2050},
		{50081657, 2250}, {50081661, 1200}, {50081665, 1200}, {50081669, 2100}, {50081673, 2000}, {50081677, 1200},
		{50081658, 2000}, {50081662, 1200}, {50081666, 1200}, {50081670, 2100}, {50081674, 1000}, {50081678, 900},
		{50081659, 400}, {50081663, 1000}, {50081667, 1000}, {50081671, 400}, {50081675, 400}, {50081679, 800},
	}

	// Event 602 [bonus reward]: 2 milestones (1x / 2x transfers), both grant 50081619 x 1.
	ev602BonusRewards = []ev602BonusReward{
		{ReqCount: 1, Reward: eventRewardItem{Template: 50081619, Count: 1}},
		{ReqCount: 2, Reward: eventRewardItem{Template: 50081619, Count: 1}},
	}

	// Event 602 [designated dungeon list] (22 dungeons -> instant 100% energy charge).
	ev602DesignatedDungeons = map[uint32]bool{
		8523: true, 100000002: true, 100000214: true, 100000177: true,
		100000212: true, 100000176: true, 100000215: true, 100000151: true,
		100002511: true, 100002512: true, 100000178: true, 100000199: true,
		100000179: true, 100000180: true, 100000181: true, 100000209: true,
		100000210: true, 100000211: true, 100000524: true, 100000525: true,
		100000523: true, 100000522: true,
	}

	// Event 367 (TimeAttendanceEvent.evt 7-day rotating daily pairs)
	ev367DailySchedule = [][]eventRewardItem{
		{{50061692, 3}, {50061703, 1}},
		{{50061693, 1}, {50061704, 1}},
		{{50061694, 1}, {50061705, 1}},
		{{50061695, 1}, {50061704, 1}},
		{{50061696, 2}, {50061706, 1}},
		{{50061701, 1}, {50061707, 1}},
		{{50061702, 1}, {50061708, 1}},
	}

	// Event 500 (UpgradableStoneEventScript.evt: Forge of Souls / Anvil of Souls)
	ev500MaterialItem uint32 = 50060799 // Soul Stone (灵魂之石)
	ev500DailyBoxItem uint32 = 50060816 // Kiri's Soul Reinforcement Box (凯丽的灵魂强化礼盒 -> 100x 50060799)
	ev500GiftBaseID   uint16 = 77       // 0x4d: starter gift flag (dismissed on calendar.xui)
	ev500GiftDailyID  uint16 = 78       // 0x4e: daily Kiri's Soul Reinforcement Box

	// targetLevel (1..15) -> {Rate out of 10000, Cost (50060799), FailPayback (50060799)}
	// Matches UpgradableStoneEventScript.evt [upgrade stone upgrade info],
	// except keeping single-player friendly zero-downgrade on failure.
	ev500UpgradeSteps = map[uint32]ev500UpgradeStep{
		1:  {Rate: 10000, Cost: 35, Payback: 0},
		2:  {Rate: 10000, Cost: 35, Payback: 0},
		3:  {Rate: 10000, Cost: 35, Payback: 0},
		4:  {Rate: 10000, Cost: 36, Payback: 0},
		5:  {Rate: 8000, Cost: 71, Payback: 7},
		6:  {Rate: 7000, Cost: 78, Payback: 8},
		7:  {Rate: 6000, Cost: 85, Payback: 9},
		8:  {Rate: 5000, Cost: 93, Payback: 9},
		9:  {Rate: 4000, Cost: 100, Payback: 10},
		10: {Rate: 3000, Cost: 107, Payback: 11},
		11: {Rate: 2500, Cost: 107, Payback: 11},
		12: {Rate: 1500, Cost: 178, Payback: 18},
		13: {Rate: 1400, Cost: 286, Payback: 300},
		14: {Rate: 1300, Cost: 427, Payback: 500},
		15: {Rate: 1200, Cost: 605, Payback: 700},
	}

	// Cumulative reinforcement milestone rewards (UpgradableStoneEventScript.evt)
	ev500MilestoneRewards = map[uint32]eventRewardItem{
		0: {50060817, 1},
		1: {50060817, 2},
		2: {50060817, 4},
		3: {50060817, 6},
		4: {50060817, 8},
		5: {50060819, 1},
		6: {50060820, 1},
		7: {50060822, 1},
		8: {50060824, 1},
		9: {50060826, 1},
	}

	// [upgrade stone change info] from UpgradableStoneEventScript.evt:
	// stoneLevel (1..15) -> {weaponReinforceTicket, weaponRefineTicket (0 if none)}.
	ev500ChangeRewards = map[uint32][2]uint32{
		1:  {50060834, 0},
		2:  {50060835, 0},
		3:  {50060836, 0},
		4:  {50060837, 0},
		5:  {50060838, 0},
		6:  {50060839, 0},
		7:  {50060840, 50060849},
		8:  {50060841, 50060850},
		9:  {50060842, 50060851},
		10: {50060843, 50060852},
		11: {50060844, 50060853},
		12: {50060845, 50060854},
		13: {50060846, 50060854},
		14: {50060847, 50060854},
		15: {50060848, 50060854},
	}

	// [upgrade stone synchronize info] from UpgradableStoneEventScript.evt:
	// resonance count (0..9+) -> 50060799 Soul Stone cost.
	ev500SyncCosts = []uint32{0, 10, 20, 30, 60, 120, 240, 480, 960, 2000}

	// Event 392 (event/dailyselectmissionevent.evt):
	// Client NOTI 1789 byte[0] carries dayIdx ([obj+0x100]=1), and DFO.exe
	// CMD 680 daily reward click (0x1414444c1) echoes dayIdx as arg(1), not selectedMission.
	ev392DayIdx = byte(1)
	// [daily mission info] 1..4: level up (1), proper dungeon clear (4), equip growth (1), daily limit mission (1)
	ev392DailyTargets = [4]byte{1, 4, 1, 1}
	ev392DailyRewards = [4]eventRewardItem{
		{50031682, 1},
		{50031683, 1},
		{50031684, 1},
		{50031685, 1},
	}
	// [step bonus mission info] 1..4: repeatable step rewards (reqPerClaim, maxClaims=2)
	ev392StepReqPerClaim = [4]byte{3, 4, 3, 4}
	ev392StepMaxClaims   = byte(2)
	ev392StepRewards     = [4]eventRewardItem{
		{50031686, 1},
		{50031687, 1},
		{50031688, 1},
		{50031689, 1},
	}

	// Event 4189: Neo: Awakened Ones Capsule Machine
	// Exact [need item index] and 50-slot [reward table] from US100 Script.pvf
	// Live/Else/Univ/2023/0221_Neo_Machine/Neo_Machine.cos.
	ev4189CoinItem    uint32 = 590005793 // Neo:觉醒胶囊机硬币 (cerashop)
	ev4189AltCoinItem uint32 = 590005891 // Neo:觉醒胶囊机硬币 (webshop fallback)
	ev4189Pool               = [50]ev4189PoolEntry{
		{1, 590005979, 1, 10000}, // 0
		{1, 590005979, 2, 10000}, // 1
		{1, 590005979, 2, 10000}, // 2
		{1, 590005979, 2, 10000}, // 3
		{1, 590005981, 1, 10000}, // 4
		{1, 590005981, 1, 10000}, // 5
		{1, 590005981, 1, 10000}, // 6
		{1, 590005986, 1, 10000}, // 7
		{1, 590005986, 1, 10000}, // 8
		{1, 590005986, 1, 10000}, // 9
		{1, 590005906, 1, 10000}, // 10
		{1, 590005808, 1, 10000}, // 11
		{2, 590005979, 3, 10000}, // 12
		{2, 590005979, 3, 10000}, // 13
		{2, 590005982, 1, 10000}, // 14
		{2, 590005982, 1, 10000}, // 15
		{2, 590005982, 1, 10000}, // 16
		{2, 590005983, 1, 10000}, // 17
		{2, 590005983, 1, 10000}, // 18
		{2, 590005983, 1, 10000}, // 19
		{2, 590005987, 1, 10000}, // 20
		{2, 590005987, 1, 10000}, // 21
		{2, 590005987, 1, 10000}, // 22
		{2, 590005906, 3, 10000}, // 23
		{2, 590005906, 5, 10000}, // 24
		{2, 590005808, 3, 10000}, // 25
		{2, 590005808, 5, 10000}, // 26
		{2, 590005979, 5, 1000},  // 27
		{2, 590005979, 5, 1000},  // 28
		{2, 590005979, 6, 1000},  // 29
		{3, 590005984, 1, 10000}, // 30
		{3, 590005984, 1, 10000}, // 31
		{3, 590005980, 1, 1000},  // 32
		{3, 590005988, 1, 1000},  // 33
		{3, 590005988, 1, 1000},  // 34
		{3, 590005988, 1, 1000},  // 35
		{3, 590005988, 1, 1000},  // 36
		{3, 590005992, 1, 100},   // 37
		{3, 590005992, 1, 100},   // 38
		{4, 590005985, 1, 10000}, // 39
		{4, 590005985, 1, 10000}, // 40
		{4, 590005980, 2, 100},   // 41
		{4, 590005991, 1, 100},   // 42
		{4, 590005993, 1, 100},   // 43
		{4, 590005993, 1, 100},   // 44
		{4, 590005995, 1, 100},   // 45
		{4, 590005994, 1, 100},   // 46
		{4, 590005994, 1, 100},   // 47
		{5, 590005998, 1, 100},   // 48
		{5, 590005996, 1, 100},   // 49
	}
)

func eventUIStateKey(account int64) string {
	return fmt.Sprintf("account:%d", account)
}

// advanceOnlineEventTime credits real elapsed wall-clock seconds since the last
// session tick to time-gated events (520, 388, 619).
func (w *worldSession) advanceOnlineEventTime(st *persistedEventUIState, now time.Time) (changed bool, crossedMilestone bool) {
	if w == nil || st == nil {
		return false, false
	}
	if w.eventLastTickAt.IsZero() {
		w.eventLastTickAt = now
		return false, false
	}
	delta := int64(now.Sub(w.eventLastTickAt).Seconds())
	if delta <= 0 {
		return false, false
	}
	if delta > 3600 {
		delta = 3600
	}
	w.eventLastTickAt = now
	d := uint32(delta)

	// Event 520: 5M (300s) & 10M (600s)
	if st.Ev520AccumSec < ev520Target10M {
		before := st.Ev520AccumSec
		st.Ev520AccumSec += d
		if st.Ev520AccumSec > ev520Target10M {
			st.Ev520AccumSec = ev520Target10M
		}
		changed = true
		if (before < ev520Target5M && st.Ev520AccumSec >= ev520Target5M) ||
			(before < ev520Target10M && st.Ev520AccumSec >= ev520Target10M) {
			crossedMilestone = true
		}
	}

	// Event 388: weekly 30-minute online mission -> +1 mining pickaxe once/week
	if st.Ev388OnlineSec < ev388OnlineMax {
		next := uint32(st.Ev388OnlineSec) + d
		if next >= uint32(ev388OnlineMax) {
			st.Ev388OnlineSec = ev388OnlineMax
			if !st.Ev388OnlineRewarded {
				st.Ev388OnlineRewarded = true
				st.Ev512Pickaxes++
				crossedMilestone = true
			}
		} else {
			st.Ev388OnlineSec = uint16(next)
		}
		changed = true
	}

	// Event 619: daily 60-minute online timer
	if st.Ev619OnlineSec < ev619OnlineMax {
		before := st.Ev619OnlineSec
		st.Ev619OnlineSec += d
		if st.Ev619OnlineSec > ev619OnlineMax {
			st.Ev619OnlineSec = ev619OnlineMax
		}
		changed = true
		if before < ev619OnlineMax && st.Ev619OnlineSec >= ev619OnlineMax {
			crossedMilestone = true
		}
	}
	if extCh, extCr := advanceExtendedOnlineTime(&st.Ext, d); extCh {
		changed = true
		if extCr {
			crossedMilestone = true
		}
	}
	return changed, crossedMilestone
}

func (w *worldSession) loadEventUIState(now time.Time) persistedEventUIState {
	var st persistedEventUIState
	var existed bool
	if w != nil && w.characters != nil && w.characters.Store != nil && w.account > 0 {
		existed, _ = w.characters.Store.Database().Get(eventUIStateTable, eventUIStateKey(w.account), &st)
	}
	day := w.activityDay(now)
	week := w.eventPolicy().WeeklyCycleKey(now)

	// Migrate legacy v0/v1 state (which pre-filled all timers/missions) to v2
	// genuine step-by-step progression while preserving already-claimed rewards.
	if st.StateVersion < eventUIStateVersion {
		st.StateVersion = eventUIStateVersion
		if existed {
			if !st.Ev520Claimed1 && !st.Ev520Claimed2 {
				st.Ev520AccumSec = 0
			} else if st.Ev520Claimed1 && !st.Ev520Claimed2 && st.Ev520AccumSec >= ev520Target10M {
				st.Ev520AccumSec = ev520Target5M
			}
			// Reset pre-filled unmined shortcut pickaxes & weekly counters
			if st.Ev512Stages == [4]uint32{} && st.Ev512Pickaxes == 10 {
				st.Ev512Pickaxes = 0
			}
			st.Ev388WeekKey = ""
			if !st.Ev619ClaimedDay {
				st.Ev619OnlineSec = 0
			}
			if st.Ev614Claimed == [4]byte{} {
				st.Ev614WeekKey = ""
			}
			if !st.Ev602Transferred && st.Ev602SavedItem == 0 && st.Ev602SearchesUsed == 0 {
				st.Ev602Energy = 0
			}
		} else {
			st.Ev602PendingIdx = -1
			st.Ev602SavedIdx = -1
		}
	}

	// Event 512 + 388: weekly reset of the 4 pickaxe missions (pickaxes & mined nodes persist).
	if st.Ev388WeekKey != week {
		st.Ev388WeekKey = week
		st.Ev512Initialized = true
		st.Ev388LastLoginDay = ""
		st.Ev388LoginDays = 0
		st.Ev388OnlineSec = 0
		st.Ev388OnlineRewarded = false
		st.Ev388DungeonClear = 0
		st.Ev388RaidClear = 0
	}
	if st.Ev388LastLoginDay != day {
		st.Ev388LastLoginDay = day
		if st.Ev388LoginDays < 3 {
			st.Ev388LoginDays++
			if st.Ev388LoginDays == 3 {
				st.Ev512Pickaxes++
			}
		}
	}

	// Event 500: Forge of Souls starts with slot 0 unlocked so the player can
	// reinforce immediately upon opening the Anvil of Souls window (0x2a6).
	if !st.Ev500Initialized {
		st.Ev500Initialized = true
		st.Ev500Slots[0].Unlocked = 1
	}

	// Event 619: daily online timer resets each calendar day.
	if st.Ev619LastDay != day {
		st.Ev619LastDay = day
		st.Ev619OnlineSec = 0
		st.Ev619ClaimedDay = false
	}

	// Event 614: weekly reset of the 4 weekly missions (starts from 0, +1 login day today).
	if st.Ev614WeekKey != week {
		st.Ev614WeekKey = week
		st.Ev614LastLoginDay = ""
		st.Ev614Progress = [4]byte{}
		st.Ev614Claimed = [4]byte{}
	}
	if st.Ev614LastLoginDay != day {
		st.Ev614LastLoginDay = day
		if st.Ev614Progress[0] < ev614MissionTargets[0] {
			st.Ev614Progress[0]++
		}
	}

	// Event 602: weekly reset of cube lab; daily reset of cube charge (0%) and 3 searches.
	// Preserve cumulative contributions & milestone claims across weekly resets so Milestone 2 is reachable.
	if st.Ev602WeekKey != week {
		st.Ev602WeekKey = week
		st.Ev602LastDay = day
		st.Ev602Energy = 0
		st.Ev602SearchesUsed = 0
		st.Ev602PendingIdx = -1
		st.Ev602SavedIdx = -1
		st.Ev602SavedItem = 0
		st.Ev602PickedIndices = nil
		st.Ev602Transferred = false
		_, st.Ev602TransferredMask = ev602WeekWireState(st.Ev602Contributions, false)
	} else {
		if st.Ev602LastDay != day {
			st.Ev602LastDay = day
			st.Ev602Energy = 0
			st.Ev602SearchesUsed = 0
			st.Ev602PendingIdx = -1
		}
		if st.Ev602SavedItem == 0 {
			st.Ev602SavedIdx = -1
		} else if st.Ev602SavedIdx < 0 || int(st.Ev602SavedIdx) >= len(ev602CubePool) || ev602CubePool[st.Ev602SavedIdx].Item != st.Ev602SavedItem {
			st.Ev602SavedIdx = -1
			for i, entry := range ev602CubePool {
				if entry.Item == st.Ev602SavedItem {
					st.Ev602SavedIdx = int32(i)
					break
				}
			}
		}
	}

	// Event 392: daily selected mission resets each calendar day; cumulative step counts persist.
	if st.Ev392LastDay != day {
		st.Ev392LastDay = day
		st.Ev392SelectedMission = 0
		st.Ev392Progress = 0
		st.Ev392DailyClaimed = false
	}

	w.initExtendedEventState(&st, day, week)

	// Advance real online elapsed time since the previous tick.
	w.advanceOnlineEventTime(&st, now)
	return st
}

func (w *worldSession) saveEventUIState(st persistedEventUIState) error {
	if w == nil || w.characters == nil || w.characters.Store == nil || w.account == 0 {
		return nil
	}
	return w.characters.Store.Database().Mutate(func(tx *db100.Tx) error {
		if w.legacyBatchPreview && w.wisdom != nil && w.wisdom.mining != nil {
			var current storage.WelcomeMiningView
			found, err := tx.Get(eventUIStateTable, eventUIStateKey(w.account), &current)
			if err != nil {
				return err
			}
			if found && current.Serial != st.Ev512MiningSerial {
				return fmt.Errorf("512 mining changed during account event refresh")
			}
		}
		return tx.Put(eventUIStateTable, eventUIStateKey(w.account), st)
	})
}

func ev388MissionRows(st persistedEventUIState) []protocol.Ev388MissionRow {
	return []protocol.Ev388MissionRow{
		{Index: 0, Completed: st.Ev388LoginDays >= 3, Progress: st.Ev388LoginDays},
		{Index: 1, Completed: st.Ev388DungeonClear >= 20, Progress: st.Ev388DungeonClear},
		{Index: 2, Completed: st.Ev388OnlineSec >= ev388OnlineMax, Progress: st.Ev388OnlineSec},
		{Index: 3, Completed: st.Ev388RaidClear >= 1, Progress: st.Ev388RaidClear},
	}
}

type ev500UpgradeStep struct {
	Rate    uint32
	Cost    uint32
	Payback uint32
}

func ev500UpgradeVariousBuff(lv uint32) uint32 {
	if lv > 15 {
		lv = 15
	}
	return 319 + lv
}

func ev500SmeltingVariousBuff(lv uint32) uint32 {
	if lv <= 6 {
		return 335
	}
	if lv <= 11 {
		return 335 + (lv - 6)
	}
	return 341
}

func ev500ResonanceBuffIDs(lv uint32) []uint32 {
	if lv == 0 {
		return nil
	}
	return []uint32{ev500UpgradeVariousBuff(lv), ev500SmeltingVariousBuff(lv)}
}

func ev500ApplyResonancePackets(prevBuffIDs []uint32, newLv uint32, actorServerID uint16) []outboundPacket {
	var pkts []outboundPacket
	if len(prevBuffIDs) > 0 {
		pkts = append(pkts, outboundPacket{
			"event_500_resonance_buff_remove", 0, protocol.NotiVariousBuffRemove,
			protocol.VariousBuffRemove(prevBuffIDs),
		})
	}
	if newLv > 0 {
		entries := []protocol.VariousBuffEntry{
			{BuffIndex: ev500UpgradeVariousBuff(newLv)},
			{BuffIndex: ev500SmeltingVariousBuff(newLv)},
		}
		pkts = append(pkts,
			outboundPacket{"event_500_resonance_buff_add", 0, protocol.NotiVariousBuffAdd, protocol.VariousBuffAdd(entries)},
			outboundPacket{"event_500_aura_on", 0, protocol.NotiEv500AuraEffect, protocol.Ev500AuraEffect(true, actorServerID)},
		)
	}
	return pkts
}

func ev500ClearResonancePackets(prevBuffIDs []uint32, actorServerID uint16) []outboundPacket {
	var pkts []outboundPacket
	if len(prevBuffIDs) > 0 {
		pkts = append(pkts, outboundPacket{
			"event_500_resonance_buff_remove", 0, protocol.NotiVariousBuffRemove,
			protocol.VariousBuffRemove(prevBuffIDs),
		})
	}
	pkts = append(pkts, outboundPacket{
		"event_500_aura_off", 0, protocol.NotiEv500AuraEffect,
		protocol.Ev500AuraEffect(false, actorServerID),
	})
	return pkts
}

func ev500StatusPacket(st persistedEventUIState) outboundPacket {
	return outboundPacket{
		"event_500_soul_anvil_status", 0, protocol.NotiEv500SoulAnvil,
		protocol.Ev500SoulAnvilStatusWithResonance(st.Ev500AccumCount, st.Ev500Slots, st.Ev500RewardMask, st.Ev500Resonance),
	}
}

func ev392StatusPacket(st persistedEventUIState) outboundPacket {
	steps := make([]protocol.Ev392OneDayPlanStep, 4)
	for i := 0; i < 4; i++ {
		steps[i] = protocol.Ev392OneDayPlanStep{
			Completed: st.Ev392StepCompleted[i],
			Claimed:   st.Ev392StepClaimed[i],
		}
	}
	return outboundPacket{
		"event_392_onedayplan_status", 0, protocol.NotiEv392OneDayPlan,
		protocol.Ev392OneDayPlanStatus(int8(ev392DayIdx), int8(st.Ev392SelectedMission), int8(st.Ev392Progress), st.Ev392DailyClaimed, steps),
	}
}

func ev4189StatusPacket(st persistedEventUIState, drawnIndex int16) outboundPacket {
	var slots [60]bool
	var drawnCount uint32
	for i := 0; i < len(ev4189Pool); i++ {
		if (st.Ev4189DrawnMask & (uint64(1) << i)) != 0 {
			slots[i] = true
			drawnCount++
		}
	}
	return outboundPacket{
		"event_4189_capsule_draw_status", 0, protocol.NotiEv4189CapsuleDraw,
		protocol.Ev4189CapsuleDrawStatus(drawnIndex, drawnCount, slots),
	}
}

func ev602WeekWireState(contributions uint32, transferred bool) (dayIndex byte, mask uint32) {
	c := contributions
	if c > 31 {
		c = 31
	}
	if transferred {
		if c == 0 {
			c = 1
		}
		weekIdx := c - 1
		return byte(weekIdx * 7), (uint32(1) << c) - 1
	}
	weekIdx := c
	if weekIdx > 30 {
		weekIdx = 30
	}
	return byte(weekIdx * 7), (uint32(1) << c) - 1
}

func ev602PickWeightedIndex(picked []byte) int32 {
	used := make(map[byte]bool, len(picked))
	for _, v := range picked {
		used[v] = true
	}
	var total uint64
	for i, entry := range ev602CubePool {
		if !used[byte(i)] {
			total += uint64(entry.Weight)
		}
	}
	ignoreUsed := total == 0
	if ignoreUsed {
		for _, entry := range ev602CubePool {
			total += uint64(entry.Weight)
		}
	}
	if total == 0 {
		return 0
	}
	var buf [8]byte
	var r uint64
	limit := (^uint64(0) / total) * total
	for {
		if _, err := rand.Read(buf[:]); err != nil {
			r = 0
			break
		}
		v := binary.LittleEndian.Uint64(buf[:])
		if v < limit {
			r = v % total
			break
		}
	}
	for i, entry := range ev602CubePool {
		if !ignoreUsed && used[byte(i)] {
			continue
		}
		w := uint64(entry.Weight)
		if r < w {
			return int32(i)
		}
		r -= w
	}
	return 0
}

func ev602Packet(st persistedEventUIState) []byte {
	pendingIdx := st.Ev602PendingIdx
	if pendingIdx < 0 || int(pendingIdx) >= len(ev602CubePool) {
		pendingIdx = -1
	}
	savedIdx := st.Ev602SavedIdx
	if st.Ev602SavedItem == 0 || savedIdx < 0 || int(savedIdx) >= len(ev602CubePool) {
		savedIdx = -1
	}
	picked := st.Ev602PickedIndices
	if savedIdx >= 0 {
		found := false
		for _, v := range picked {
			if v == byte(savedIdx) {
				found = true
				break
			}
		}
		if !found {
			cp := make([]byte, len(picked), len(picked)+1)
			copy(cp, picked)
			if len(cp) < 20 {
				cp = append(cp, byte(savedIdx))
			} else {
				cp[0] = byte(savedIdx)
			}
			picked = cp
		}
	}
	dayIdx, mask := ev602WeekWireState(st.Ev602Contributions, st.Ev602Transferred)
	return protocol.Ev602RiaCubeLabStatus(protocol.Ev602CubeLabState{
		DayIndex:        dayIdx,
		HasPendingItem:  pendingIdx >= 0,
		SavedItemIdx:    savedIdx,
		PickedIndices:   picked,
		TransferredMask: mask,
		DailySearches:   st.Ev602SearchesUsed,
		MilestoneMask:   st.Ev602MilestoneMask,
		TimerSeconds:    900,
		EnergyPoints:    st.Ev602Energy,
		CurrentItemIdx:  pendingIdx,
	})
}

func ev512CanMineNode(stages [4]uint32, stage, node uint32) bool {
	if stage > 3 || node > 4 {
		return false
	}
	bit := uint32(1) << node
	if (stages[stage] & bit) != 0 {
		return false // already mined/opened
	}
	if stage > 0 && (stages[stage-1]&(1<<4)) == 0 {
		return false // previous stage's cave must be opened first
	}
	if node == 4 {
		return (stages[stage] & 0x0f) == 0x0f // all 4 nodes in this stage must be mined before opening cave / final chest
	}
	if node > 0 && (stages[stage]&(1<<(node-1))) == 0 {
		return false // mine nodes sequentially 0 -> 1 -> 2 -> 3
	}
	return true
}

// interactiveEventInitPackets returns all per-event state-sync NOTI packets
// needed after NOTI 108 so every enabled event UI renders real live timers,
// real mission counts, and step-by-step unlock state on login or hot-reload.
func (w *worldSession) interactiveEventInitPackets(pol events.Policy, now time.Time) []outboundPacket {
	if w == nil || w.account == 0 {
		return nil
	}
	w.eventLastTickAt = now
	st := w.loadEventUIState(now)
	_ = w.saveEventUIState(st)
	day := w.activityDay(now)
	var out []outboundPacket

	if pol.ExpEventEnabled && pol.ExpMultiplier > 1.0 {
		out = append(out, outboundPacket{
			"event_520_status", 0, protocol.NotiEv520ReverseHotTime,
			protocol.Ev520ReverseHotTimeStatus(st.Ev520AccumSec, st.Ev520Claimed1, st.Ev520Claimed2, 100),
		})
	}
	if pol.Extra.SeriaWelcomeEnabled {
		missions := protocol.Ev388Missions(ev388MissionRows(st))
		out = append(out,
			outboundPacket{"event_388_missions_weekly", 0, protocol.NotiEv388MissionWeekly, missions},
			outboundPacket{"event_388_missions_daily", 0, protocol.NotiEv388MissionDaily, missions},
			outboundPacket{"event_512_mining_status", 0, protocol.NotiEv512DungeonMining, protocol.Ev512DungeonMiningStatus(st.Ev512Pickaxes, st.Ev512Stages)},
			outboundPacket{"event_388_mining_ping", 0, protocol.NotiEv388MiningPing, protocol.Ev388MiningPing(uint16(st.Ev512Pickaxes))},
		)
	}
	if pol.Extra.DailyCheckinEnabled {
		justChecked := false
		if st.Ev515LastCheckDay != day && st.Ev515Days < 28 {
			st.Ev515Days++
			st.Ev515LastCheckDay = day
			justChecked = true
			_ = w.saveEventUIState(st)
		}
		out = append(out, outboundPacket{
			"event_515_attendance_status", 0, protocol.NotiEv515EverydayConnect,
			protocol.Ev515EverydayConnectStatus(true, justChecked, st.Ev515Days, st.Ev515DailyMask, st.Ev515AccumMask),
		})
	}
	if pol.Fatigue.BurningEnabled || pol.Fatigue.WeekendDouble || pol.Fatigue.ZeroCost || pol.Fatigue.BonusLimit > 0 {
		claimedToday := uint32(0)
		if st.Ev619ClaimedDay {
			claimedToday = 1
		}
		out = append(out, outboundPacket{
			"event_619_dailycheck_status", 0, protocol.NotiEv619DailyCheck,
			protocol.Ev619DailyCheckStatus(st.Ev619OnlineSec, st.Ev619PickedMask, claimedToday, st.Ev619TotalDays, st.Ev619BonusMask),
		})
	}
	if pol.WeeklyDungeon.Enabled {
		out = append(out, outboundPacket{
			"event_614_melody_status", 0, protocol.NotiEv614Melody,
			protocol.Ev614MelodyStatus(st.Ev614Progress, st.Ev614Claimed, st.Ev614TotalCleared, st.Ev614LineMask),
		})
	}
	if (pol.DropEventEnabled && (pol.DropRateMultiplier > 1.0 || pol.GoldMultiplier > 1.0)) ||
		(pol.CardEventEnabled && pol.CardGoldMultiplier > 1.0) {
		out = append(out, outboundPacket{
			"event_602_cubelab_status", 0, protocol.NotiEv602RiaCubeLab,
			ev602Packet(st),
		})
	}
	if pol.HellParty.Enabled {
		dailyClaimed := byte(0)
		if st.Ev500DailyClaimDay == day {
			dailyClaimed = 1
		}
		out = append(out,
			ev500StatusPacket(st),
			outboundPacket{
				"event_gift_reset", 0, protocol.NotiEventGiftReset,
				protocol.EventGiftStatus([]protocol.EventGiftEntry{
					{GiftID: ev500GiftBaseID, Claimed: 1},
					{GiftID: ev500GiftDailyID, Claimed: dailyClaimed},
				}),
			},
		)
		if st.Ev500Resonance.Active == 1 && st.Ev500Resonance.Slot < 3 && st.Ev500Resonance.CharName == w.role.Name {
			if lv := st.Ev500Slots[st.Ev500Resonance.Slot].Upgrade; lv > 0 {
				out = append(out, ev500ApplyResonancePackets(nil, lv, w.role.WireID)...)
			}
		}
	}
	if pol.DailyChallenge.Enabled {
		out = append(out, ev392StatusPacket(st))
	}
	// Always sync Event 4189 (Neo Capsule Machine) so Dawn Seria's window 0x563
	// renders the player's persisted pool state immediately on open.
	out = append(out, ev4189StatusPacket(st, -1))
	out = append(out, w.syncSummerAttendance(pol, now, true)...)
	out = append(out, w.syncLotus(pol, now, true)...)
	out = append(out, w.wisdomOpenPackets(now)...)
	out = append(out, w.pixelTrialInitPackets(now)...)
	out = append(out, w.syncSpacetimeStatus(pol, now, true)...)
	out = append(out, w.halloweenInventorySync(now)...)
	out = append(out, w.halloweenDailySync(now)...)
	out = append(out, w.extendedEventInitPackets(pol, st, now)...)
	return out
}

// onInteractiveEventTick persists real elapsed online time during gameplay and
// pushes live state refreshes whenever a timed milestone is crossed.
func (w *worldSession) onInteractiveEventTick(pol events.Policy, now time.Time) []outboundPacket {
	if w == nil || w.account == 0 || w.eventLastTickAt.IsZero() {
		return nil
	}
	var st persistedEventUIState
	if w.characters == nil || w.characters.Store == nil {
		return nil
	}
	ok, _ := w.characters.Store.Database().Get(eventUIStateTable, eventUIStateKey(w.account), &st)
	if !ok || st.StateVersion < eventUIStateVersion {
		return nil
	}
	changed, crossed := w.advanceOnlineEventTime(&st, now)
	if !changed {
		return nil
	}
	_ = w.saveEventUIState(st)
	if !crossed {
		return nil
	}
	var out []outboundPacket
	if pol.ExpEventEnabled && pol.ExpMultiplier > 1.0 {
		out = append(out, outboundPacket{
			"event_520_status", 0, protocol.NotiEv520ReverseHotTime,
			protocol.Ev520ReverseHotTimeStatus(st.Ev520AccumSec, st.Ev520Claimed1, st.Ev520Claimed2, 100),
		})
	}
	if pol.Extra.SeriaWelcomeEnabled {
		missions := protocol.Ev388Missions(ev388MissionRows(st))
		out = append(out,
			outboundPacket{"event_388_missions_daily", 0, protocol.NotiEv388MissionDaily, missions},
			outboundPacket{"event_512_mining_status", 0, protocol.NotiEv512DungeonMining, protocol.Ev512DungeonMiningStatus(st.Ev512Pickaxes, st.Ev512Stages)},
		)
	}
	if pol.Fatigue.BurningEnabled || pol.Fatigue.WeekendDouble || pol.Fatigue.ZeroCost || pol.Fatigue.BonusLimit > 0 {
		claimedToday := uint32(0)
		if st.Ev619ClaimedDay {
			claimedToday = 1
		}
		out = append(out, outboundPacket{
			"event_619_dailycheck_status", 0, protocol.NotiEv619DailyCheck,
			protocol.Ev619DailyCheckStatus(st.Ev619OnlineSec, st.Ev619PickedMask, claimedToday, st.Ev619TotalDays, st.Ev619BonusMask),
		})
	}
	if pol.Extra.ExtendedEventsEnabled {
		out = append(out, ev599StatusPacket(st.Ext, now), ev620StatusPacket(st.Ext))
	}
	return out
}

// onInteractiveEventFatigue advances fatigue-driven weekly missions (Event 614 Mission 2).
func (w *worldSession) onInteractiveEventFatigue(now time.Time, spent uint16) []outboundPacket {
	if w == nil || w.account == 0 || spent == 0 {
		return nil
	}
	pol := w.eventPolicy()
	if !pol.WeeklyDungeon.Enabled {
		return nil
	}
	st := w.loadEventUIState(now)
	if st.Ev614Progress[2] >= ev614MissionTargets[2] {
		return nil
	}
	next := uint16(st.Ev614Progress[2]) + spent
	if next > uint16(ev614MissionTargets[2]) {
		next = uint16(ev614MissionTargets[2])
	}
	st.Ev614Progress[2] = byte(next)
	_ = w.saveEventUIState(st)
	return []outboundPacket{{
		"event_614_melody_status", 0, protocol.NotiEv614Melody,
		protocol.Ev614MelodyStatus(st.Ev614Progress, st.Ev614Claimed, st.Ev614TotalCleared, st.Ev614LineMask),
	}}
}

// onInteractiveEventClear increments real dungeon-clear counters across active events.
func (w *worldSession) onInteractiveEventClear(now time.Time) []outboundPacket {
	return w.onInteractiveEventClearWithResult(now, dungeonClearSummary{})
}

func (w *worldSession) onInteractiveEventClearWithResult(now time.Time, clear dungeonClearSummary) []outboundPacket {
	if w == nil || w.account == 0 {
		return nil
	}
	pol := w.eventPolicy()
	st := w.loadEventUIState(now)
	var out []outboundPacket
	changed := false
	isHighTier := w.activeDungeon != nil && (w.activeDungeon.Definition.BasisLevel >= 95 || w.activeDungeon.HasHellRoom)

	if pol.Extra.SeriaWelcomeEnabled {
		ev388Changed := false
		if st.Ev388DungeonClear < 20 {
			st.Ev388DungeonClear++
			if st.Ev388DungeonClear == 20 {
				st.Ev512Pickaxes++
			}
			ev388Changed = true
		}
		if isHighTier && st.Ev388RaidClear < 1 {
			st.Ev388RaidClear = 1
			st.Ev512Pickaxes++
			ev388Changed = true
		}
		if ev388Changed {
			changed = true
			missions := protocol.Ev388Missions(ev388MissionRows(st))
			out = append(out,
				outboundPacket{"event_388_missions_daily", 0, protocol.NotiEv388MissionDaily, missions},
				outboundPacket{"event_512_mining_status", 0, protocol.NotiEv512DungeonMining, protocol.Ev512DungeonMiningStatus(st.Ev512Pickaxes, st.Ev512Stages)},
			)
		}
	}

	if (pol.Fatigue.BurningEnabled || pol.Fatigue.WeekendDouble || pol.Fatigue.ZeroCost || pol.Fatigue.BonusLimit > 0) && st.Ev619OnlineSec < ev619OnlineMax {
		st.Ev619OnlineSec += ev619ClearSec
		if st.Ev619OnlineSec > ev619OnlineMax {
			st.Ev619OnlineSec = ev619OnlineMax
		}
		changed = true
		claimedToday := uint32(0)
		if st.Ev619ClaimedDay {
			claimedToday = 1
		}
		out = append(out, outboundPacket{
			"event_619_dailycheck_status", 0, protocol.NotiEv619DailyCheck,
			protocol.Ev619DailyCheckStatus(st.Ev619OnlineSec, st.Ev619PickedMask, claimedToday, st.Ev619TotalDays, st.Ev619BonusMask),
		})
	}

	if pol.WeeklyDungeon.Enabled {
		ev614Changed := false
		if isHighTier && st.Ev614Progress[1] < ev614MissionTargets[1] {
			st.Ev614Progress[1] = ev614MissionTargets[1]
			ev614Changed = true
		}
		if st.Ev614Progress[2] < ev614MissionTargets[2] {
			next := uint16(st.Ev614Progress[2]) + 10
			if next > uint16(ev614MissionTargets[2]) {
				next = uint16(ev614MissionTargets[2])
			}
			st.Ev614Progress[2] = byte(next)
			ev614Changed = true
		}
		if st.Ev614Progress[3] < ev614MissionTargets[3] {
			st.Ev614Progress[3]++
			ev614Changed = true
		}
		if ev614Changed {
			changed = true
			out = append(out, outboundPacket{
				"event_614_melody_status", 0, protocol.NotiEv614Melody,
				protocol.Ev614MelodyStatus(st.Ev614Progress, st.Ev614Claimed, st.Ev614TotalCleared, st.Ev614LineMask),
			})
		}
	}

	if (pol.DropEventEnabled || pol.CardEventEnabled) && st.Ev602Energy < 100 {
		isDesignated := w.activeDungeon != nil && ev602DesignatedDungeons[w.activeDungeon.Definition.ID]
		gain := uint32(34)
		if isHighTier || isDesignated {
			gain = 100
		}
		st.Ev602Energy += gain
		if st.Ev602Energy > 100 {
			st.Ev602Energy = 100
		}
		changed = true
		out = append(out, outboundPacket{
			"event_602_cubelab_status", 0, protocol.NotiEv602RiaCubeLab,
			ev602Packet(st),
		})
	}
	if pol.DailyChallenge.Enabled && st.Ev392SelectedMission >= 1 && st.Ev392SelectedMission <= 4 && !st.Ev392DailyClaimed {
		mIdx := st.Ev392SelectedMission - 1
		target := ev392DailyTargets[mIdx]
		if st.Ev392Progress < target {
			shouldInc := false
			switch st.Ev392SelectedMission {
			case 1: // level up (also credited on dungeon clear for max-level characters)
				var lvlState struct {
					Level int `json:"level"`
				}
				_ = json.Unmarshal(w.role.State, &lvlState)
				shouldInc = lvlState.Level >= 100
			case 2: // proper dungeon clear (4 clears)
				shouldInc = true
			case 4: // daily limit mission clear (1 clear)
				shouldInc = true
			}
			if shouldInc {
				st.Ev392Progress++
				changed = true
				out = append(out, ev392StatusPacket(st))
			}
		}
	}
	if pol.Extra.ExtendedEventsEnabled {
		out = append(out, w.advanceExtendedEventClear(&st, clear)...)
		changed = true
	}
	if changed {
		_ = w.saveEventUIState(st)
	}
	return out
}

// onInteractiveEventLevelUp advances Event 392 Mission 1 ("升级!", target=1)
// whenever a character gains a level from combat, dungeon clear, quest reward, or GM.
func (w *worldSession) onInteractiveEventLevelUp(now time.Time) []outboundPacket {
	out := w.levelUpStatusPackets()
	if w == nil || w.account == 0 {
		return out
	}
	pol := w.eventPolicy()
	if pol.DailyChallenge.Enabled {
		st := w.loadEventUIState(now)
		if st.Ev392SelectedMission == 1 && !st.Ev392DailyClaimed && st.Ev392Progress < ev392DailyTargets[0] {
			st.Ev392Progress++
			_ = w.saveEventUIState(st)
			out = append(out, ev392StatusPacket(st))
		}
	}
	if pol.Extra.ExtendedEventsEnabled && w.level >= 30 && w.characters != nil {
		st := w.loadEventUIState(now)
		if st.Ext.Ev802SeasonCounts[5] == 0 {
			st.Ext.Ev802SeasonCounts[5] = 1
			_ = w.saveEventUIState(st)
			out = append(out, ev802StatusPacket(st.Ext))
		}
	}
	return out
}

// onInteractiveEventQuestFinish advances Event 392 Mission 4 ("完成有限任务!", target=1)
// when the player completes a quest.
func (w *worldSession) onInteractiveEventQuestFinish(now time.Time) []outboundPacket {
	if w == nil || w.account == 0 {
		return nil
	}
	if !w.eventPolicy().DailyChallenge.Enabled {
		return nil
	}
	st := w.loadEventUIState(now)
	if st.Ev392SelectedMission != 4 || st.Ev392DailyClaimed || st.Ev392Progress >= ev392DailyTargets[3] {
		return nil
	}
	st.Ev392Progress++
	_ = w.saveEventUIState(st)
	return []outboundPacket{ev392StatusPacket(st)}
}

// onInteractiveEventEquipUpgrade advances Event 392 Mission 3 (equip growth) when
// the player upgrades/reinforces/amplifies/purifies equipment.
func (w *worldSession) onInteractiveEventEquipUpgrade(now time.Time) []outboundPacket {
	if w == nil || w.account == 0 {
		return nil
	}
	if !w.eventPolicy().DailyChallenge.Enabled {
		return nil
	}
	st := w.loadEventUIState(now)
	if st.Ev392SelectedMission != 3 || st.Ev392DailyClaimed || st.Ev392Progress >= ev392DailyTargets[2] {
		return nil
	}
	st.Ev392Progress++
	_ = w.saveEventUIState(st)
	return []outboundPacket{ev392StatusPacket(st)}
}

// handleEventCommand processes client CMD 680 (0x2a8 action/claim) and CMD 681
// (0x2a9 query/reset) across all active US100 event windows with strict
// step-by-step prerequisite enforcement.
func (w *worldSession) handleEventCommand(ctx context.Context, cmdID uint16, plaintext []byte, now time.Time) ([]outboundPacket, error) {
	if w != nil && w.role.ID == 0 {
		if pkts, handled, err := w.handleCharacterSelectEventCommand(cmdID, plaintext, now); handled {
			return pkts, err
		}
		return nil, fmt.Errorf("world session not ready for event command %d", cmdID)
	}
	if w == nil || w.characters == nil || w.loot == nil || w.role.ID == 0 {
		return nil, fmt.Errorf("world session not ready for event command %d", cmdID)
	}
	req, err := protocol.DecodeEventCommand(plaintext)
	if err != nil {
		return nil, err
	}
	// Event 157 is a shared native reward family. Its replacement server path
	// is explicit opt-in; the original shared client config is not changed.
	if w.halloween != nil && req.EventID == protocol.EventNPCReturnItem {
		return w.claimHalloweenDaily(ctx, cmdID, plaintext, now)
	}
	if req.EventID == uint32(protocol.EventIDSummerAttendance) {
		return w.handleSummerAttendance(ctx, cmdID, req, len(plaintext), now)
	}
	if req.EventID == uint32(protocol.EventIDSpacetime) {
		return w.handleSpacetimeStory(ctx, cmdID, plaintext, now)
	}
	if req.EventID == protocol.EventIDLotus {
		return w.handleLotus(ctx, cmdID, plaintext, now)
	}
	if req.EventID == protocol.EventIDWisdomSimulator {
		return w.handleWisdom(ctx, cmdID, plaintext, now)
	}
	if req.EventID == protocol.EventIDPixelWarrior {
		return w.handlePixelOpenTrial(ctx, cmdID, plaintext, now)
	}
	if req.EventID == uint32(eventIDSeriaWelcome) && w.legacyBatchPreview && w.wisdom != nil && w.wisdom.mining != nil {
		return w.handlePairedWelcomeMining(ctx, cmdID, plaintext, req, now)
	}
	st := w.loadEventUIState(now)
	day := w.activityDay(now)
	var out []outboundPacket

	grantItem := func(eventKey, model string, item eventRewardItem) error {
		if item.Template == 0 || item.Count == 0 {
			return nil
		}
		pkts, gerr := w.grantActivityReward(ctx, eventKey, model, 0, item.Template, item.Count, 0, day, 0)
		if gerr != nil {
			return gerr
		}
		out = append(out, pkts...)
		return nil
	}

	arg := func(i int) uint32 {
		if i >= 0 && i < len(req.Args) {
			return req.Args[i]
		}
		return 0
	}

	grantExtItem := func(eventKey, model string, item eventRewardItem) ([]outboundPacket, error) {
		if item.Template == 0 || item.Count == 0 {
			return nil, nil
		}
		return w.grantActivityReward(ctx, eventKey, model, 0, item.Template, item.Count, 0, day, 0)
	}
	if extOut, handled, extErr := w.handleExtendedEventCommand(ctx, cmdID, req, plaintext, now, &st, grantExtItem); handled {
		return extOut, extErr
	}

	switch req.EventID {
	case uint32(eventIDExpHotTime): // 520: Reverse Hot Time (0=5M/300s, 1=10M/600s)
		slot := arg(0)
		reward, ok := ev520Rewards[slot]
		if !ok {
			return []outboundPacket{{"event_520_refused", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)}}, nil
		}
		requiredSec := ev520Target5M
		if slot == 1 {
			requiredSec = ev520Target10M
		}
		if st.Ev520AccumSec < requiredSec {
			_ = w.saveEventUIState(st)
			return []outboundPacket{
				{"event_520_not_ready", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)},
				{"event_520_status", 0, protocol.NotiEv520ReverseHotTime, protocol.Ev520ReverseHotTimeStatus(st.Ev520AccumSec, st.Ev520Claimed1, st.Ev520Claimed2, 100)},
			}, nil
		}
		already := (slot == 0 && st.Ev520Claimed1) || (slot == 1 && st.Ev520Claimed2)
		if !already {
			key := "ev520_claim:5m"
			if slot == 1 {
				key = "ev520_claim:10m"
			}
			if err := grantItem(key, "us100-ev520-reward-v1", reward); err != nil {
				return nil, err
			}
			if slot == 0 {
				st.Ev520Claimed1 = true
			} else {
				st.Ev520Claimed2 = true
			}
			_ = w.saveEventUIState(st)
		}
		var ackParams [10]uint32
		ackParams[0] = slot
		ackParams[1] = reward.Template
		out = append(out,
			outboundPacket{"event_520_ack", 1, protocol.CmdEventAction, protocol.EventActionSuccess(req.EventID, ackParams)},
			outboundPacket{"event_520_status", 0, protocol.NotiEv520ReverseHotTime, protocol.Ev520ReverseHotTimeStatus(st.Ev520AccumSec, st.Ev520Claimed1, st.Ev520Claimed2, 100)},
		)
		return out, nil

	case uint32(eventIDSeriaWelcome): // 512: Dungeon Mining (strict sequential nodes + pickaxe cost)
		stage := arg(0)
		node := arg(1)
		if !w.eventPolicy().Extra.SeriaWelcomeEnabled || cmdID != protocol.CmdEventAction ||
			(len(plaintext) != 12 && (len(plaintext) != 16 || arg(2) != 0)) || stage > 3 || node > 4 {
			return []outboundPacket{{"event_512_refused", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)}}, nil
		}
		if st.Ev512Pickaxes == 0 || !ev512CanMineNode(st.Ev512Stages, stage, node) {
			_ = w.saveEventUIState(st)
			return []outboundPacket{
				{"event_512_not_ready", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)},
				{"event_512_mining_status", 0, protocol.NotiEv512DungeonMining, protocol.Ev512DungeonMiningStatus(st.Ev512Pickaxes, st.Ev512Stages)},
			}, nil
		}
		st.Ev512Pickaxes--
		st.Ev512Stages[stage] |= uint32(1) << node
		if reward, ok := ev512Rewards[stage*10+node]; ok {
			key := fmt.Sprintf("ev512_mine:%d:%d", stage, node)
			if err := grantItem(key, "us100-ev512-mining-v1", reward); err != nil {
				return nil, err
			}
		}
		_ = w.saveEventUIState(st)
		out = append(out,
			outboundPacket{"event_512_mining_status", 0, protocol.NotiEv512DungeonMining, protocol.Ev512DungeonMiningStatus(st.Ev512Pickaxes, st.Ev512Stages)},
			outboundPacket{"event_388_mining_ping", 0, protocol.NotiEv388MiningPing, protocol.Ev388MiningPing(uint16(st.Ev512Pickaxes))},
		)
		return out, nil

	case uint32(eventIDMiningMission): // 388: Mining Weekly Mission online heartbeat (30s client poll)
		// advanceOnlineEventTime already credited real elapsed seconds in loadEventUIState.
		_ = w.saveEventUIState(st)
		missions := protocol.Ev388Missions(ev388MissionRows(st))
		out = append(out,
			outboundPacket{"event_388_missions_daily", 0, protocol.NotiEv388MissionDaily, missions},
			outboundPacket{"event_512_mining_status", 0, protocol.NotiEv512DungeonMining, protocol.Ev512DungeonMiningStatus(st.Ev512Pickaxes, st.Ev512Stages)},
		)
		return out, nil

	case uint32(eventIDDailyCheckin): // 515: Everyday Connect Attendance (1 day/calendar day)
		if st.Ev515LastCheckDay != day && st.Ev515Days < 28 {
			st.Ev515Days++
			st.Ev515LastCheckDay = day
		}
		claimDaily := func(d uint32) error {
			if d < 1 || d > 28 || d > uint32(st.Ev515Days) || (st.Ev515DailyMask&(1<<d)) != 0 {
				return nil
			}
			reward, ok := ev515DailyRewards[d]
			if !ok {
				return nil
			}
			if ev515NewbieBonusDays[d] {
				reward.Count *= 2
			}
			key := fmt.Sprintf("ev515_daily:%d", d)
			if err := grantItem(key, "us100-ev515-daily-v1", reward); err != nil {
				return err
			}
			st.Ev515DailyMask |= 1 << d
			return nil
		}
		claimAccum := func(m uint32) error {
			if m > uint32(st.Ev515Days) || (st.Ev515AccumMask&(1<<m)) != 0 {
				return nil
			}
			reward, ok := ev515AccumRewards[m]
			if !ok {
				return nil
			}
			key := fmt.Sprintf("ev515_accum:%d", m)
			if err := grantItem(key, "us100-ev515-accum-v1", reward); err != nil {
				return err
			}
			st.Ev515AccumMask |= 1 << m
			return nil
		}

		action := arg(0)
		targetDay := arg(1)
		switch action {
		case 1:
			if err := claimDaily(targetDay); err != nil {
				return nil, err
			}
		case 2:
			if err := claimAccum(targetDay); err != nil {
				return nil, err
			}
		case 3: // allRecvBtn: claim only already-unlocked days/milestones
			for d := uint32(1); d <= uint32(st.Ev515Days) && d <= 28; d++ {
				if err := claimDaily(d); err != nil {
					return nil, err
				}
			}
			for _, m := range []uint32{5, 15, 25} {
				if err := claimAccum(m); err != nil {
					return nil, err
				}
			}
		}
		_ = w.saveEventUIState(st)
		out = append(out, outboundPacket{
			"event_515_attendance_status", 0, protocol.NotiEv515EverydayConnect,
			protocol.Ev515EverydayConnectStatus(true, false, st.Ev515Days, st.Ev515DailyMask, st.Ev515AccumMask),
		})
		return out, nil

	case uint32(eventIDFatigueBurning): // 619: Time Guide Stone Daily Check (3600s daily + 5/10 milestones)
		sub := arg(0)
		var ackParams [10]uint32
		if cmdID == protocol.CmdEventQuery {
			switch sub {
			case 2:
				// CMD 681 sub=2: Reset daily pick pool once >= 3 gifts picked (does NOT bypass daily limit).
				if bits.OnesCount32(st.Ev619PickedMask) >= 3 {
					st.Ev619PickedMask = 0
					_ = w.saveEventUIState(st)
				}
			case 1:
				// Query only
			}
		} else if sub == 1 {
			// CMD 680 sub=1: Daily random gift claim requires 3600s online (or clear bonus) and unclaimed today.
			if st.Ev619OnlineSec < ev619OnlineMax || st.Ev619ClaimedDay {
				_ = w.saveEventUIState(st)
				claimedToday := uint32(0)
				if st.Ev619ClaimedDay {
					claimedToday = 1
				}
				return []outboundPacket{
					{"event_619_not_ready", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)},
					{"event_619_dailycheck_status", 0, protocol.NotiEv619DailyCheck, protocol.Ev619DailyCheckStatus(st.Ev619OnlineSec, st.Ev619PickedMask, claimedToday, st.Ev619TotalDays, st.Ev619BonusMask)},
				}, nil
			}
			pickIdx := -1
			for i := 0; i < len(ev619DailyPool); i++ {
				if (st.Ev619PickedMask & (1 << uint(i))) == 0 {
					pickIdx = i
					break
				}
			}
			if pickIdx == -1 {
				st.Ev619PickedMask = 0
				pickIdx = 0
			}
			reward := ev619DailyPool[pickIdx]
			key := fmt.Sprintf("ev619_daily:%s:%d", day, st.Ev619TotalDays+1)
			if err := grantItem(key, "us100-ev619-daily-v1", reward); err != nil {
				return nil, err
			}
			st.Ev619PickedMask |= 1 << uint(pickIdx)
			st.Ev619ClaimedDay = true
			st.Ev619LastDay = day
			st.Ev619TotalDays++
			_ = w.saveEventUIState(st)
			ackParams[0] = 1
			ackParams[5] = uint32(pickIdx)
			out = append(out, outboundPacket{"event_619_ack", 1, protocol.CmdEventAction, protocol.EventActionSuccess(req.EventID, ackParams)})
		} else if sub == 2 {
			// CMD 680 sub=2: Bonus milestone claim strictly gated by Ev619TotalDays >= 5 / 10.
			bIdx := int(arg(1))
			if bIdx < 0 || bIdx >= len(ev619BonusRewards) || st.Ev619TotalDays < ev619BonusThresholds[bIdx] || (st.Ev619BonusMask&(1<<uint(bIdx))) != 0 {
				_ = w.saveEventUIState(st)
				claimedToday := uint32(0)
				if st.Ev619ClaimedDay {
					claimedToday = 1
				}
				return []outboundPacket{
					{"event_619_bonus_not_ready", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)},
					{"event_619_dailycheck_status", 0, protocol.NotiEv619DailyCheck, protocol.Ev619DailyCheckStatus(st.Ev619OnlineSec, st.Ev619PickedMask, claimedToday, st.Ev619TotalDays, st.Ev619BonusMask)},
				}, nil
			}
			reward := ev619BonusRewards[bIdx]
			key := fmt.Sprintf("ev619_bonus:%d", bIdx)
			if err := grantItem(key, "us100-ev619-bonus-v1", reward); err != nil {
				return nil, err
			}
			st.Ev619BonusMask |= 1 << uint(bIdx)
			_ = w.saveEventUIState(st)
			ackParams[2] = 1
			out = append(out, outboundPacket{"event_619_ack", 1, protocol.CmdEventAction, protocol.EventActionSuccess(req.EventID, ackParams)})
		}
		claimedToday := uint32(0)
		if st.Ev619ClaimedDay {
			claimedToday = 1
		}
		out = append(out, outboundPacket{
			"event_619_dailycheck_status", 0, protocol.NotiEv619DailyCheck,
			protocol.Ev619DailyCheckStatus(st.Ev619OnlineSec, st.Ev619PickedMask, claimedToday, st.Ev619TotalDays, st.Ev619BonusMask),
		})
		return out, nil

	case uint32(eventIDWeeklyDungeon): // 614: Melody for Adventurers (strict targets + 1 per mission)
		sub := arg(0)
		idx := int(arg(1))
		if sub == 1 {
			if idx < 0 || idx >= len(ev614MissionRewards) || st.Ev614Claimed[idx] != 0 || st.Ev614Progress[idx] < ev614MissionTargets[idx] {
				_ = w.saveEventUIState(st)
				return []outboundPacket{
					{"event_614_not_ready", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)},
					{"event_614_melody_status", 0, protocol.NotiEv614Melody, protocol.Ev614MelodyStatus(st.Ev614Progress, st.Ev614Claimed, st.Ev614TotalCleared, st.Ev614LineMask)},
				}, nil
			}
			reward := ev614MissionRewards[idx]
			key := fmt.Sprintf("ev614_mission:%s:%d", st.Ev614WeekKey, idx)
			if err := grantItem(key, "us100-ev614-mission-v1", reward); err != nil {
				return nil, err
			}
			st.Ev614Claimed[idx] = 1
			if st.Ev614TotalCleared < 16 {
				st.Ev614TotalCleared++
			}
			_ = w.saveEventUIState(st)
		} else if sub == 2 {
			if idx < 0 || idx >= len(ev614LineRewards) || st.Ev614TotalCleared < ev614LineTargets[idx] || (st.Ev614LineMask&(1<<uint(idx))) != 0 {
				_ = w.saveEventUIState(st)
				return []outboundPacket{
					{"event_614_line_not_ready", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)},
					{"event_614_melody_status", 0, protocol.NotiEv614Melody, protocol.Ev614MelodyStatus(st.Ev614Progress, st.Ev614Claimed, st.Ev614TotalCleared, st.Ev614LineMask)},
				}, nil
			}
			reward := ev614LineRewards[idx]
			key := fmt.Sprintf("ev614_line:%d", idx)
			if err := grantItem(key, "us100-ev614-line-v1", reward); err != nil {
				return nil, err
			}
			st.Ev614LineMask |= 1 << uint(idx)
			_ = w.saveEventUIState(st)
		}
		out = append(out, outboundPacket{
			"event_614_melody_status", 0, protocol.NotiEv614Melody,
			protocol.Ev614MelodyStatus(st.Ev614Progress, st.Ev614Claimed, st.Ev614TotalCleared, st.Ev614LineMask),
		})
		return out, nil

	case uint32(eventIDDropGoldBoost): // 602: Ria's Special Cube Lab II (charge 100% -> search -> save -> transfer -> milestone)
		sub := arg(0)
		addPicked := func(idx byte) {
			for _, v := range st.Ev602PickedIndices {
				if v == idx {
					return
				}
			}
			if len(st.Ev602PickedIndices) < 20 {
				st.Ev602PickedIndices = append(st.Ev602PickedIndices, idx)
				return
			}
			// Keep SavedItemIdx present in PickedIndices (client requirement at 0x140bdf63e).
			for i, v := range st.Ev602PickedIndices {
				if st.Ev602SavedIdx < 0 || v != byte(st.Ev602SavedIdx) {
					st.Ev602PickedIndices[i] = idx
					return
				}
			}
			st.Ev602PickedIndices[0] = idx
		}
		if cmdID == protocol.CmdEventQuery {
			switch sub {
			case 1: // Search cube requires not transferred, 100% energy, < 3 searches today, no unresolved pending item
				if st.Ev602Transferred || st.Ev602Energy < 100 || st.Ev602SearchesUsed >= 3 || st.Ev602PendingIdx >= 0 {
					_ = w.saveEventUIState(st)
					return []outboundPacket{
						{"event_602_search_not_ready", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)},
						{"event_602_cubelab_status", 0, protocol.NotiEv602RiaCubeLab, ev602Packet(st)},
					}, nil
				}
				pick := ev602PickWeightedIndex(st.Ev602PickedIndices)
				st.Ev602PendingIdx = pick
				addPicked(byte(pick))
				st.Ev602SearchesUsed++
				_ = w.saveEventUIState(st)
			case 2: // Save pending item (arg1 == 1) or discard (arg1 == 0)
				if st.Ev602Transferred || st.Ev602PendingIdx < 0 || int(st.Ev602PendingIdx) >= len(ev602CubePool) {
					_ = w.saveEventUIState(st)
					return []outboundPacket{
						{"event_602_save_not_ready", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)},
						{"event_602_cubelab_status", 0, protocol.NotiEv602RiaCubeLab, ev602Packet(st)},
					}, nil
				}
				addPicked(byte(st.Ev602PendingIdx))
				if arg(1) == 1 {
					st.Ev602SavedIdx = st.Ev602PendingIdx
					st.Ev602SavedItem = ev602CubePool[st.Ev602PendingIdx].Item
				}
				st.Ev602PendingIdx = -1
				_ = w.saveEventUIState(st)
			case 3: // Query only
			}
		} else {
			switch sub {
			case 1: // Transfer saved item requires a saved item and not yet transferred this week
				if st.Ev602Transferred || st.Ev602SavedIdx < 0 || st.Ev602SavedItem == 0 {
					_ = w.saveEventUIState(st)
					return []outboundPacket{
						{"event_602_transfer_not_ready", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)},
						{"event_602_cubelab_status", 0, protocol.NotiEv602RiaCubeLab, ev602Packet(st)},
					}, nil
				}
				key := fmt.Sprintf("ev602_transfer:%s:%d", st.Ev602WeekKey, st.Ev602Contributions+1)
				if err := grantItem(key, "us100-ev602-transfer-v1", eventRewardItem{st.Ev602SavedItem, 1}); err != nil {
					return nil, err
				}
				st.Ev602Transferred = true
				st.Ev602Contributions++
				_, st.Ev602TransferredMask = ev602WeekWireState(st.Ev602Contributions, true)
				st.Ev602SavedIdx = -1
				st.Ev602SavedItem = 0
				st.Ev602PendingIdx = -1
				_ = w.saveEventUIState(st)
			case 2: // Claim contribution milestone mIdx (0..len(ev602BonusRewards)-1)
				mIdx := arg(1)
				if int(mIdx) >= len(ev602BonusRewards) || st.Ev602Contributions < ev602BonusRewards[mIdx].ReqCount || (st.Ev602MilestoneMask&(1<<mIdx)) != 0 {
					_ = w.saveEventUIState(st)
					return []outboundPacket{
						{"event_602_milestone_not_ready", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)},
						{"event_602_cubelab_status", 0, protocol.NotiEv602RiaCubeLab, ev602Packet(st)},
					}, nil
				}
				key := fmt.Sprintf("ev602_milestone:%d", mIdx)
				if err := grantItem(key, "us100-ev602-milestone-v1", ev602BonusRewards[mIdx].Reward); err != nil {
					return nil, err
				}
				st.Ev602MilestoneMask |= 1 << mIdx
				_ = w.saveEventUIState(st)
			}
		}
		out = append(out, outboundPacket{
			"event_602_cubelab_status", 0, protocol.NotiEv602RiaCubeLab,
			ev602Packet(st),
		})
		return out, nil

	case uint32(eventIDMileageBonus): // 367: Time Attendance (1 claim per calendar day, rotating 7-day rewards)
		var ackParams [10]uint32
		if st.Ev367LastClaimDay == day {
			return []outboundPacket{{"event_367_already_claimed", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)}}, nil
		}
		rewards := ev367DailySchedule[int(st.Ev367ClaimCount)%len(ev367DailySchedule)]
		for i, r := range rewards {
			key := fmt.Sprintf("ev367_daily:%s:%d", day, i)
			if err := grantItem(key, "us100-ev367-daily-v1", r); err != nil {
				return nil, err
			}
		}
		st.Ev367LastClaimDay = day
		st.Ev367ClaimCount++
		_ = w.saveEventUIState(st)
		ackParams[0] = uint32(len(rewards))
		for i, r := range rewards {
			ackParams[1+i*2] = r.Template
			ackParams[2+i*2] = r.Count
		}
		ackParams[9] = 1
		out = append(out, outboundPacket{"event_367_ack", 1, protocol.CmdEventAction, protocol.EventActionSuccess(req.EventID, ackParams)})
		return out, nil

	case uint32(eventIDHellParty): // 500: Forge of Souls / Anvil of Souls (UpgradableStoneEventScript.evt)
		if cmdID == protocol.CmdEventQuery {
			sub := arg(0)
			slot := arg(2)
			if slot > 2 {
				return []outboundPacket{{"event_500_refused", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)}}, nil
			}
			switch sub {
			case 2:
				// CMD 681 (Window 0x2ac @ 0x140321458): args = [2, 1, slotIdx(0..2)] -> extract Soul Stone to ticket(s)
				sl := st.Ev500Slots[slot]
				if sl.Unlocked == 0 || sl.Extracted != 0 || sl.Upgrade < 1 {
					return []outboundPacket{
						{"event_500_extract_refused", 1, cmdID, protocol.EventCommandRefused(cmdID, 0x64, req.EventID)},
						ev500StatusPacket(st),
					}, nil
				}
				pair, ok := ev500ChangeRewards[sl.Upgrade]
				if !ok || pair[0] == 0 {
					return []outboundPacket{{"event_500_extract_refused", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)}}, nil
				}
				if err := grantItem(fmt.Sprintf("ev500_extract:%d:reinforce", slot), "us100-ev500-extract-v1", eventRewardItem{Template: pair[0], Count: 1}); err != nil {
					return nil, err
				}
				if pair[1] > 0 {
					if err := grantItem(fmt.Sprintf("ev500_extract:%d:refine", slot), "us100-ev500-extract-v1", eventRewardItem{Template: pair[1], Count: 1}); err != nil {
						return nil, err
					}
				}
				wasResonatedHere := st.Ev500Resonance.Active == 1 && st.Ev500Resonance.Slot == byte(slot)
				wasResonatedChar := wasResonatedHere && st.Ev500Resonance.CharName == w.role.Name
				if wasResonatedHere {
					st.Ev500Resonance.Active = 0
				}
				st.Ev500Slots[slot].Extracted = 1
				_ = w.saveEventUIState(st)
				var ackParams [10]uint32
				ackParams[0] = 2
				ackParams[1] = 1
				ackParams[2] = slot
				out = append(out,
					outboundPacket{"event_500_extract_ack", 1, protocol.CmdEventQuery, protocol.EventActionSuccess(req.EventID, ackParams)},
					ev500StatusPacket(st),
				)
				if wasResonatedChar {
					out = append(out, ev500ClearResonancePackets(ev500ResonanceBuffIDs(sl.Upgrade), w.role.WireID)...)
				}
				return out, nil

			case 1:
				// CMD 681: args = [1, _, slotIdx(0..2)] -> weapon resonance / synchronize
				sl := st.Ev500Slots[slot]
				if sl.Unlocked == 0 || sl.Upgrade < 1 {
					return []outboundPacket{
						{"event_500_sync_refused", 1, cmdID, protocol.EventCommandRefused(cmdID, 0x64, req.EventID)},
						ev500StatusPacket(st),
					}, nil
				}
				costIdx := int(st.Ev500Resonance.Count)
				if costIdx >= len(ev500SyncCosts) {
					costIdx = len(ev500SyncCosts) - 1
				}
				cost := ev500SyncCosts[costIdx]
				if cost > 0 {
					key := fmt.Sprintf("ev500_sync:%d:%d", slot, st.Ev500Resonance.Count+1)
					matPkts, paid, cerr := w.consumeBagMaterial(ctx, key, "us100-ev500-sync-v1", ev500MaterialItem, cost)
					if cerr != nil {
						return nil, cerr
					}
					if !paid {
						return []outboundPacket{{"event_500_no_material", 1, cmdID, protocol.EventCommandRefused(cmdID, 0x12, req.EventID)}}, nil
					}
					out = append(out, matPkts...)
				}
				var prevBuffs []uint32
				if st.Ev500Resonance.Active == 1 && st.Ev500Resonance.Slot < 3 && st.Ev500Resonance.CharName == w.role.Name {
					prevBuffs = ev500ResonanceBuffIDs(st.Ev500Slots[st.Ev500Resonance.Slot].Upgrade)
				}
				st.Ev500Resonance = protocol.Ev500ResonanceState{
					Active:   1,
					Count:    st.Ev500Resonance.Count + 1,
					Slot:     byte(slot),
					CharName: w.role.Name,
				}
				_ = w.saveEventUIState(st)
				var ackParams [10]uint32
				ackParams[0] = 1
				ackParams[1] = 1
				ackParams[2] = slot
				out = append(out,
					outboundPacket{"event_500_sync_ack", 1, protocol.CmdEventQuery, protocol.EventActionSuccess(req.EventID, ackParams)},
					ev500StatusPacket(st),
				)
				out = append(out, ev500ApplyResonancePackets(prevBuffs, sl.Upgrade, w.role.WireID)...)
				return out, nil

			default:
				// CMD 681 (0x140d1e0d0): args = [0, 0, slotIdx(0..2)] -> reinforce Soul Stone
				if st.Ev500Slots[slot].Extracted != 0 {
					return []outboundPacket{{"event_500_already_extracted", 1, cmdID, protocol.EventCommandRefused(cmdID, 0x64, req.EventID)}}, nil
				}
				if slot > 0 && st.Ev500Slots[slot].Unlocked == 0 {
					return []outboundPacket{
						{"event_500_slot_locked", 1, cmdID, protocol.EventCommandRefused(cmdID, 0x64, req.EventID)},
						ev500StatusPacket(st),
					}, nil
				}
				curLv := st.Ev500Slots[slot].Upgrade
				if curLv >= 15 {
					return []outboundPacket{{"event_500_max_level", 1, cmdID, protocol.EventCommandRefused(cmdID, 0x64, req.EventID)}}, nil
				}
				nextLv := curLv + 1
				step, ok := ev500UpgradeSteps[nextLv]
				if !ok {
					return []outboundPacket{{"event_500_refused", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)}}, nil
				}
				rate, cost := step.Rate, step.Cost
				key := fmt.Sprintf("ev500_forge:%d:%d", slot, st.Ev500AccumCount+1)
				matPkts, paid, cerr := w.consumeBagMaterial(ctx, key, "us100-ev500-forge-v1", ev500MaterialItem, cost)
				if cerr != nil {
					return nil, cerr
				}
				if !paid {
					return []outboundPacket{{"event_500_no_material", 1, cmdID, protocol.EventCommandRefused(cmdID, 0x12, req.EventID)}}, nil
				}
				out = append(out, matPkts...)

				success := uint32(1)
				if rate < 10000 {
					var rb [4]byte
					_, _ = rand.Read(rb[:])
					roll := binary.LittleEndian.Uint32(rb[:]) % 10000
					if roll >= rate {
						success = 0
					}
				}
				st.Ev500AccumCount++
				st.Ev500Slots[slot].Unlocked = 1
				st.Ev500Slots[slot].TryCount++
				if success == 1 {
					st.Ev500Slots[slot].Upgrade = nextLv
					if nextLv >= 10 && slot+1 < 3 {
						st.Ev500Slots[slot+1].Unlocked = 1
					}
				} else if step.Payback > 0 {
					paybackKey := fmt.Sprintf("ev500_payback:%d:%d", slot, st.Ev500AccumCount)
					if err := grantItem(paybackKey, "us100-ev500-payback-v1", eventRewardItem{Template: ev500MaterialItem, Count: step.Payback}); err != nil {
						return nil, err
					}
				}
				_ = w.saveEventUIState(st)
				var ackParams [10]uint32
				ackParams[0] = 0
				ackParams[1] = success
				ackParams[2] = st.Ev500Slots[slot].Upgrade
				out = append(out,
					outboundPacket{"event_500_forge_ack", 1, protocol.CmdEventQuery, protocol.EventActionSuccess(req.EventID, ackParams)},
					ev500StatusPacket(st),
				)
				if nextLv >= 13 {
					noticeLv := uint16(curLv)
					if success == 1 {
						noticeLv = uint16(nextLv)
					}
					out = append(out, outboundPacket{
						"event_500_upgrade_notice", 0, protocol.NotiEv500UpgradeNotice,
						protocol.Ev500UpgradeNotice(success == 1, w.role.WireID, noticeLv),
					})
				}
				if success == 1 && st.Ev500Resonance.Active == 1 && st.Ev500Resonance.Slot == byte(slot) && st.Ev500Resonance.CharName == w.role.Name {
					out = append(out, ev500ApplyResonancePackets(ev500ResonanceBuffIDs(curLv), nextLv, w.role.WireID)...)
				}
				return out, nil
			}
		}
		// CMD 680 (0x140d1e010): args = [rewardIdx] -> claim cumulative reward
		idx := arg(0)
		if idx < 32 && (st.Ev500RewardMask&(1<<idx)) == 0 {
			reward, ok := ev500MilestoneRewards[idx]
			if !ok {
				reward = eventRewardItem{Template: 50060817, Count: 1}
			}
			key := fmt.Sprintf("ev500_reward:%d", idx)
			if err := grantItem(key, "us100-ev500-reward-v1", reward); err != nil {
				return nil, err
			}
			st.Ev500RewardMask |= 1 << idx
			_ = w.saveEventUIState(st)
		}
		var ackParams [10]uint32
		ackParams[0] = idx
		out = append(out,
			outboundPacket{"event_500_reward_ack", 1, protocol.CmdEventAction, protocol.EventActionSuccess(req.EventID, ackParams)},
			ev500StatusPacket(st),
		)
		return out, nil

	case uint32(eventIDDailyChallenge): // 392: Daily DFO Planner / Daily Select Mission (Window 0x29f)
		action := arg(0)
		targetIdx := arg(1)
		if cmdID == protocol.CmdEventQuery {
			// CMD 681 (0x1414449b2 / 0x141444e1b):
			//   args = [1, 1..4] -> select or re-select today's daily mission
			//   args = [1, 0]    -> reset an uncompleted daily mission ("未完成的任务可以重新选择并继续进行")
			if action != 1 || targetIdx > 4 {
				return []outboundPacket{{"event_392_refused", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)}}, nil
			}
			completedCur := st.Ev392SelectedMission >= 1 && st.Ev392SelectedMission <= 4 &&
				st.Ev392Progress >= ev392DailyTargets[st.Ev392SelectedMission-1]
			if st.Ev392DailyClaimed || (completedCur && st.Ev392SelectedMission != byte(targetIdx)) {
				return []outboundPacket{
					{"event_392_already_selected", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)},
					ev392StatusPacket(st),
				}, nil
			}
			if st.Ev392SelectedMission != byte(targetIdx) {
				st.Ev392SelectedMission = byte(targetIdx)
				st.Ev392Progress = 0
			}
			_ = w.saveEventUIState(st)
			var ackParams [10]uint32
			ackParams[0] = action
			ackParams[1] = targetIdx
			return []outboundPacket{
				{"event_392_select_ack", 1, protocol.CmdEventQuery, protocol.EventActionSuccess(req.EventID, ackParams)},
				ev392StatusPacket(st),
			}, nil
		}
		// CMD 680:
		//   action=1 (0x1414444d5): args = [1, missionIdx (1..4)] -> claim today's completed daily mission reward
		//   action=4 (0x141444616) / action=2 (0x141444586): args = [4, stepIdx0 (0..3)] -> claim repeatable step bonus
		switch action {
		case 1:
			sel := st.Ev392SelectedMission
			if sel < 1 || sel > 4 {
				return []outboundPacket{
					{"event_392_daily_not_ready", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)},
					ev392StatusPacket(st),
				}, nil
			}
			// Real DFO.exe UI (0x1414444c1) sends arg(1)=dayIdx (=1) for all selected
			// missions 1..4, while debug/test callers (0x141444e80) may pass arg(1)=sel.
			if targetIdx != uint32(ev392DayIdx) && targetIdx != uint32(sel) {
				return []outboundPacket{
					{"event_392_refused", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)},
					ev392StatusPacket(st),
				}, nil
			}
			mIdx := sel - 1
			if st.Ev392DailyClaimed || st.Ev392Progress < ev392DailyTargets[mIdx] {
				return []outboundPacket{
					{"event_392_daily_not_ready", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)},
					ev392StatusPacket(st),
				}, nil
			}
			key := fmt.Sprintf("ev392_daily:%s:%d", day, sel)
			if err := grantItem(key, "us100-ev392-daily-v1", ev392DailyRewards[mIdx]); err != nil {
				return nil, err
			}
			st.Ev392DailyClaimed = true
			if st.Ev392StepCompleted[mIdx] < 255 {
				st.Ev392StepCompleted[mIdx]++
			}
			_ = w.saveEventUIState(st)
			var ackParams [10]uint32
			ackParams[0] = action
			ackParams[1] = targetIdx
			out = append(out,
				outboundPacket{"event_392_daily_ack", 1, protocol.CmdEventAction, protocol.EventActionSuccess(req.EventID, ackParams)},
				ev392StatusPacket(st),
			)
			return out, nil

		case 2, 4:
			if targetIdx >= 4 {
				return []outboundPacket{{"event_392_refused", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)}}, nil
			}
			claimed := st.Ev392StepClaimed[targetIdx]
			need := (claimed + 1) * ev392StepReqPerClaim[targetIdx]
			if claimed >= ev392StepMaxClaims || st.Ev392StepCompleted[targetIdx] < need {
				return []outboundPacket{
					{"event_392_step_not_ready", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)},
					ev392StatusPacket(st),
				}, nil
			}
			key := fmt.Sprintf("ev392_step:%d:%d", targetIdx, claimed+1)
			if err := grantItem(key, "us100-ev392-step-v1", ev392StepRewards[targetIdx]); err != nil {
				return nil, err
			}
			st.Ev392StepClaimed[targetIdx]++
			_ = w.saveEventUIState(st)
			var ackParams [10]uint32
			ackParams[0] = action
			ackParams[1] = targetIdx
			out = append(out,
				outboundPacket{"event_392_step_ack", 1, protocol.CmdEventAction, protocol.EventActionSuccess(req.EventID, ackParams)},
				ev392StatusPacket(st),
			)
			return out, nil

		default:
			return []outboundPacket{{"event_392_refused", 1, cmdID, protocol.EventCommandRefused(cmdID, 2, req.EventID)}}, nil
		}

	case uint32(protocol.EventIDCapsuleDraw): // 4189: Neo Capsule Machine (CMD 681 @ 0x1401f4a70)
		action := arg(0)
		switch action {
		case 1: // Draw 1 capsule from remaining undrawn pool slots
			var avail []int
			var totalWeight uint64
			for i, entry := range ev4189Pool {
				if (st.Ev4189DrawnMask & (uint64(1) << i)) == 0 {
					avail = append(avail, i)
					w := uint64(entry.Weight)
					if w == 0 {
						w = 1
					}
					totalWeight += w
				}
			}
			if len(avail) == 0 || totalWeight == 0 {
				return []outboundPacket{ev4189StatusPacket(st, -1)}, nil
			}
			coinKey := fmt.Sprintf("ev4189_coin:%d", st.Ev4189TotalDraws+1)
			matPkts, paid, cerr := w.consumeBagMaterial(ctx, coinKey, "us100-ev4189-coin-v1", ev4189CoinItem, 1)
			if cerr != nil {
				return nil, cerr
			}
			if !paid {
				matPkts, paid, cerr = w.consumeBagMaterial(ctx, coinKey, "us100-ev4189-coin-v1", ev4189AltCoinItem, 1)
				if cerr != nil {
					return nil, cerr
				}
			}
			if !paid {
				return []outboundPacket{ev4189StatusPacket(st, -1)}, nil
			}
			out = append(out, matPkts...)
			if bagAfterCoin, berr := inventory.ReadBag(w.role.State); berr == nil {
				if djUpd, djErr := w.space2AUpdatePayload(bagAfterCoin); djErr == nil {
					out = append(out, outboundPacket{"ev4189_space2a_updated", 0, 14, djUpd})
				}
			}

			var rb [8]byte
			_, _ = rand.Read(rb[:])
			roll := binary.LittleEndian.Uint64(rb[:]) % totalWeight
			picked := avail[0]
			var acc uint64
			for _, idx := range avail {
				w := uint64(ev4189Pool[idx].Weight)
				if w == 0 {
					w = 1
				}
				acc += w
				if roll < acc {
					picked = idx
					break
				}
			}

			st.Ev4189DrawnMask |= uint64(1) << picked
			st.Ev4189TotalDraws++
			_ = w.saveEventUIState(st)

			entry := ev4189Pool[picked]
			rewKey := fmt.Sprintf("ev4189_draw:%d:%d", st.Ev4189TotalDraws, picked)
			if err := grantItem(rewKey, "us100-ev4189-reward-v1", eventRewardItem{Template: entry.Template, Count: entry.Count}); err != nil {
				return nil, err
			}
			out = append(out, ev4189StatusPacket(st, int16(picked)))
			return out, nil

		case 2: // Reset capsule machine pool back to all 50 available
			st.Ev4189DrawnMask = 0
			st.Ev4189ResetCount++
			_ = w.saveEventUIState(st)
			return []outboundPacket{ev4189StatusPacket(st, -1)}, nil

		default: // Query / state refresh
			return []outboundPacket{ev4189StatusPacket(st, -1)}, nil
		}

	default:
		var empty [10]uint32
		return []outboundPacket{{"event_generic_ack", 1, cmdID, protocol.EventActionSuccess(req.EventID, empty)}}, nil
	}
}

// eventGiftAckSafeState returns the `claimed` byte to place in ACK 643 (0x283).
//
// In US100 DFO_unpacked.exe (EventGiftManager.cpp @ 0x142fad4e0..0x142fad5c8),
// when ACK 643 has claimed == 1, the handler searches m_giftInfoMap (+0x28,
// loaded from PVF Event/EventGift.evt, which only defines giftID 89 in US100).
// If giftID is missing from m_giftInfoMap (e.g. Event 500 giftIDs 77 and 78),
// `rsi` stays NULL (0) and the wcscmp loop at 0x142fad5b0 immediately crashes
// with an access violation reading [0x0]. Sending claimed == 2 in ACK 643
// skips that buggy lookup (jne 0x142fad5e1), resets the client request timer
// (+0x260 = -1), and lets the immediately following NOTI 559 (0x142fad740)
// safely set m_claimStateMap[giftID] = 1 without touching m_giftInfoMap.
func eventGiftAckSafeState(giftID uint16) byte {
	if giftID == 89 {
		return 1
	}
	return 2
}

// handleEventGiftCommand processes CMD 643 (0x283, CMDPACKET_REQUEST_EVENT_GIFT),
// including Event 500 daily Kiri's Soul Reinforcement Box (giftID 78 / 0x4e -> 50060816).
func (w *worldSession) handleEventGiftCommand(ctx context.Context, plaintext []byte, now time.Time) ([]outboundPacket, error) {
	if w == nil || w.characters == nil || w.loot == nil || w.role.ID == 0 {
		return nil, fmt.Errorf("world session not ready for event gift command")
	}
	giftID, err := protocol.DecodeRequestEventGift(plaintext)
	if err != nil {
		return nil, err
	}
	st := w.loadEventUIState(now)
	day := w.activityDay(now)
	var out []outboundPacket

	switch giftID {
	case ev500GiftDailyID, ev500GiftBaseID:
		if giftID == ev500GiftDailyID && st.Ev500DailyClaimDay == day {
			return []outboundPacket{
				{"event_gift_already_claimed", 1, protocol.CmdRequestEventGift, protocol.RequestEventGiftRefused(0x13)},
			}, nil
		}
		key := fmt.Sprintf("ev500_gift:%d:%s", giftID, day)
		pkts, gerr := w.grantActivityReward(ctx, key, "us100-ev500-gift-v1", 0, ev500DailyBoxItem, 1, 0, day, 0)
		if gerr != nil {
			return nil, gerr
		}
		out = append(out, pkts...)
		if giftID == ev500GiftDailyID {
			st.Ev500DailyClaimDay = day
		}
		_ = w.saveEventUIState(st)
		dailyClaimed := byte(0)
		if st.Ev500DailyClaimDay == day {
			dailyClaimed = 1
		}
		out = append(out,
			outboundPacket{"event_gift_ack", 1, protocol.CmdRequestEventGift, protocol.RequestEventGiftSuccess(giftID, eventGiftAckSafeState(giftID))},
			outboundPacket{"event_gift_update", 0, protocol.NotiEventGiftUpdate, protocol.EventGiftStatus([]protocol.EventGiftEntry{
				{GiftID: ev500GiftBaseID, Claimed: 1},
				{GiftID: ev500GiftDailyID, Claimed: dailyClaimed},
			})},
		)
		return out, nil
	default:
		ackState := eventGiftAckSafeState(giftID)
		pkts := []outboundPacket{
			{"event_gift_ack", 1, protocol.CmdRequestEventGift, protocol.RequestEventGiftSuccess(giftID, ackState)},
		}
		if ackState != 1 {
			pkts = append(pkts, outboundPacket{
				"event_gift_update", 0, protocol.NotiEventGiftUpdate,
				protocol.EventGiftStatus([]protocol.EventGiftEntry{{GiftID: giftID, Claimed: 1}}),
			})
		}
		return pkts, nil
	}
}

var errInsufficientEventMaterial = fmt.Errorf("insufficient event material")

func (w *worldSession) consumeBagMaterial(ctx context.Context, key, model string, template, need uint32) ([]outboundPacket, bool, error) {
	if need == 0 {
		return nil, true, nil
	}
	useAcctSpace2A := inventory.IsAradAdventureSpace2ATemplate(template) && w.characters != nil && w.characters.Store != nil && w.account != 0
	var acctSpace2A map[uint32]uint32
	if useAcctSpace2A {
		acctSpace2A, _ = w.characters.Store.AccountSpace2A(w.account)
	}
	var consumed bool
	var ordinaryChanged bool
	var bagMutated bool
	var acctTake uint32
	var emptied []uint16
	saved, applied, err := w.characters.Store.CommitCharacterEvent(ctx, w.account, w.role.ID, w.role.ConfigVersion, key, model, func(current storage.Character) (json.RawMessage, json.RawMessage, error) {
		consumed = false
		ordinaryChanged = false
		bagMutated = false
		acctTake = 0
		emptied = nil
		b, err := inventory.ReadBag(current.State)
		if err != nil {
			return nil, nil, err
		}
		var acctHave uint64
		if useAcctSpace2A && acctSpace2A != nil {
			acctHave = uint64(acctSpace2A[template])
		}
		total := acctHave
		if b.Space2A != nil {
			total += uint64(b.Space2A[template])
		}
		for _, it := range b.Items {
			if it.Template == template {
				total += uint64(it.Amount)
			}
		}
		if total < uint64(need) {
			// Return an error so CommitCharacterEvent rolls back cleanly without
			// burning the idempotency key in character_events (critical when
			// trying primary then fallback coin templates or retrying after earning coins).
			return nil, nil, errInsufficientEventMaterial
		}
		rem := need
		if b.Space2A != nil && b.Space2A[template] > 0 {
			nextMap := make(map[uint32]uint32, len(b.Space2A))
			for k, v := range b.Space2A {
				if k != 0 && v > 0 {
					nextMap[k] = v
				}
			}
			cur := nextMap[template]
			if cur > rem {
				nextMap[template] = cur - rem
				rem = 0
			} else {
				rem -= cur
				delete(nextMap, template)
			}
			b.Space2A = nextMap
			bagMutated = true
		}
		if rem > 0 {
			kept := b.Items[:0]
			for _, it := range b.Items {
				if it.Template == template && rem > 0 {
					ordinaryChanged = true
					bagMutated = true
					if it.Amount > rem {
						it.Amount -= rem
						rem = 0
						kept = append(kept, it)
					} else {
						rem -= it.Amount
						emptied = append(emptied, it.Slot)
					}
					continue
				}
				kept = append(kept, it)
			}
			b.Items = kept
		}
		if rem > 0 && useAcctSpace2A {
			acctTake = rem
			rem = 0
		}
		if rem > 0 {
			return nil, nil, errInsufficientEventMaterial
		}
		updated := current.State
		if bagMutated {
			updated, err = inventory.SaveBag(current.State, b)
			if err != nil {
				return nil, nil, err
			}
		}
		consumed = true
		receipt, err := json.Marshal(map[string]any{"ok": true, "template": template, "spent": need})
		return updated, receipt, err
	})
	if err != nil {
		if err == errInsufficientEventMaterial {
			return nil, false, nil
		}
		return nil, false, err
	}
	if !applied || !consumed {
		return nil, false, nil
	}
	if acctTake > 0 {
		updatedAcct, uerr := w.characters.Store.UpdateAccountSpace2A(w.account, map[uint32]int64{template: -int64(acctTake)})
		if uerr != nil {
			return nil, false, uerr
		}
		acctSpace2A = updatedAcct
	}
	saved.WireID = w.role.WireID
	w.role = saved
	b, err := inventory.ReadBag(saved.State)
	if err != nil {
		return nil, true, err
	}
	var out []outboundPacket
	if isAccountEventSpace2AItem(template) {
		var djUpd []byte
		var djErr error
		if useAcctSpace2A {
			djUpd, djErr = danjiSpaceUpdatePayloadForWithAccount(b, acctSpace2A, template)
		} else {
			djUpd, djErr = w.space2AUpdatePayload(b, template)
		}
		if djErr != nil {
			return nil, true, djErr
		}
		out = append(out, outboundPacket{"event_space2a_material_consumed", 0, 14, djUpd})
	}
	if !isAccountEventSpace2AItem(template) || ordinaryChanged {
		rows := b.Rows()
		for _, s := range emptied {
			rows = append(rows, protocol.EmptySlotItem(s))
		}
		sort.Slice(rows, func(i, j int) bool {
			return binary.LittleEndian.Uint16(rows[i][:]) < binary.LittleEndian.Uint16(rows[j][:])
		})
		update, err := protocol.US224InventoryUpdate(rows)
		if err != nil {
			return nil, true, err
		}
		out = append(out, outboundPacket{"event_material_consumed", 0, 14, update})
	}
	return out, true, nil
}
