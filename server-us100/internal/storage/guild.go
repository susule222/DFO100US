package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"dfolan/internal/db100"
)

const (
	guildTable            = "guilds"
	guildSeqName          = "guilds"
	guildMinCustomID      = int64(1000)
	GuildCreateCostGold   = uint32(300000)
	GuildMaxLevel         = byte(30)
	GuildDefaultMaxMember = uint16(100)
	GuildCargoMaxCap      = uint32(56)
)

var (
	ErrGuildNotFound      = errors.New("guild not found")
	ErrGuildNameExists    = errors.New("guild name already exists")
	ErrAlreadyInGuild     = errors.New("character is already in a guild")
	ErrNotInGuild         = errors.New("character is not in a guild")
	ErrGuildFull          = errors.New("guild member limit reached")
	ErrGuildCargoFull     = errors.New("guild cargo is full")
	ErrGuildCargoSlotBusy = errors.New("guild cargo slot is occupied")
	ErrGuildCargoEmpty    = errors.New("guild cargo slot is empty")
	ErrGuildProtected     = errors.New("cannot disband system guild")
	ErrGuildInsufficient  = errors.New("insufficient guild fund")
	ErrGuildCargoMax      = errors.New("guild cargo already at max capacity")

	DefaultGuildGradeNames = [6]string{
		"会长",
		"副会长",
		"优秀成员",
		"普通成员",
		"见习成员",
		"新成员",
	}
	DefaultGuildGradePerms = [6]uint32{
		0xFFFF,
		0x7FFF,
		0x00FF,
		0x000F,
		0x0003,
		0x0001,
	}
)

type GuildMember struct {
	CharID        int64  `json:"char_id"`
	AccountID     int64  `json:"account_id,omitempty"`
	Name          string `json:"name"`
	Job           byte   `json:"job"`
	GrowType      byte   `json:"grow_type"`
	SecGrow       byte   `json:"sec_grow,omitempty"`
	Level         byte   `json:"level"`
	Grade         byte   `json:"grade"` // 0=Master, 1=Vice, 2=Senior, 3=Member, 4=Newbie, 5=Guest
	Memo          string `json:"memo,omitempty"`
	Online        bool   `json:"online,omitempty"`
	IsAI          bool   `json:"is_ai,omitempty"`
	LastLoginUnix uint32 `json:"last_login_unix,omitempty"`
	LastAttendDay string `json:"last_attend_day,omitempty"`
	JoinedAtUnix  uint32 `json:"joined_at_unix,omitempty"`
	Coins         uint32 `json:"coins,omitempty"`
	TotalPoint    uint32 `json:"total_point,omitempty"`
	WeekPoint     uint32 `json:"week_point,omitempty"`
	TodayPoint    uint32 `json:"today_point,omitempty"`
	LastPointDay  string `json:"last_point_day,omitempty"`
}

type GuildJoinRequest struct {
	CharID      int64  `json:"char_id"`
	AccountID   int64  `json:"account_id,omitempty"`
	CharName    string `json:"char_name"`
	Job         byte   `json:"job"`
	GrowType    byte   `json:"grow_type"`
	SecGrow     byte   `json:"sec_grow,omitempty"`
	Level       byte   `json:"level"`
	Intro       string `json:"intro,omitempty"`
	RequestUnix uint32 `json:"request_unix"`
	ServerID    byte   `json:"server_id"`
	Online      bool   `json:"online,omitempty"`
}

type GuildActiveContent struct {
	Type       byte   `json:"type"`
	ID         uint32 `json:"id"`
	Flag       byte   `json:"flag"`
	ExpireUnix uint32 `json:"expire_unix"`
}

type GuildCargoItem struct {
	Slot      uint16          `json:"slot"`
	Template  uint32          `json:"template"`
	Amount    uint32          `json:"amount"`
	EquipJSON json.RawMessage `json:"equip_json,omitempty"`
}

type GuildCargoLog struct {
	Action    byte   `json:"action"` // 1=push, 2=pop, 3=move, 4=upgrade
	ItemID    uint32 `json:"item_id"`
	Amount    uint32 `json:"amount"`
	Timestamp uint32 `json:"timestamp"`
	CharName  string `json:"char_name"`
}

type GuildMileageLog struct {
	Timestamp    uint32 `json:"timestamp"`
	CharName     string `json:"char_name"`
	Action       byte   `json:"action"` // 5=earn/donate, 7=buy, default 0x0b
	ContentID    uint32 `json:"content_id,omitempty"`
	MileageDelta uint32 `json:"mileage_delta"`
}

type AccountGuildSummary struct {
	GuildID   uint32
	CharName  string
	GuildName string
	Grade     byte
}

type GuildBoardPost struct {
	ID        uint32 `json:"id"`
	Author    string `json:"author"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	Timestamp uint32 `json:"timestamp"`
}

type Guild struct {
	ID               uint32               `json:"id"`
	Name             string               `json:"name"`
	Level            byte                 `json:"level"`
	SubLevel         byte                 `json:"sub_level,omitempty"`
	MaxMembers       uint16               `json:"max_members"`
	Exp              uint32               `json:"exp"`
	Fund             uint32               `json:"fund"`
	Mileage          uint32               `json:"mileage"`
	Score            uint32               `json:"score"`
	Mark             uint32               `json:"mark,omitempty"`
	Notice           string               `json:"notice,omitempty"`
	PromoteMsg       string               `json:"promote_msg,omitempty"`
	JoinMode         byte                 `json:"join_mode"` // 0=auto join, 1=approval
	RecommendChannel uint16               `json:"recommend_channel,omitempty"`
	FlagAura1        uint32               `json:"flag_aura1,omitempty"`
	FlagAura2        uint32               `json:"flag_aura2,omitempty"`
	GuildSpec        uint16               `json:"guild_spec,omitempty"`
	ModeFlags        [7]byte              `json:"mode_flags,omitempty"`
	AgitLevel        byte                 `json:"agit_level,omitempty"`
	HasAgit          bool                 `json:"has_agit,omitempty"`
	CreateUnix       uint32               `json:"create_unix"`
	IsAI             bool                 `json:"is_ai,omitempty"`
	GradeNames       [6]string            `json:"grade_names"`
	GradePerms       [6]uint32            `json:"grade_perms"`
	Members          []GuildMember        `json:"members"`
	JoinRequests     []GuildJoinRequest   `json:"join_requests,omitempty"`
	ActiveContents   []GuildActiveContent `json:"active_contents,omitempty"`
	CargoCapacity    uint32               `json:"cargo_capacity"`
	Cargo            []GuildCargoItem     `json:"cargo,omitempty"`
	CargoLogs        []GuildCargoLog      `json:"cargo_logs,omitempty"`
	MileageLogs      []GuildMileageLog    `json:"mileage_logs,omitempty"`
	BoardPosts       []GuildBoardPost     `json:"board_posts,omitempty"`
	RecentChat       []string             `json:"recent_chat,omitempty"`
}

func (g *Guild) MasterName() string {
	if g == nil || len(g.Members) == 0 {
		return ""
	}
	for _, m := range g.Members {
		if m.Grade == 0 {
			return m.Name
		}
	}
	return g.Members[0].Name
}

func (g *Guild) FindMember(charID int64) (int, *GuildMember) {
	if g == nil {
		return -1, nil
	}
	for i := range g.Members {
		if g.Members[i].CharID == charID {
			return i, &g.Members[i]
		}
	}
	return -1, nil
}

func (g *Guild) FindMemberByName(name string) (int, *GuildMember) {
	if g == nil {
		return -1, nil
	}
	want := strings.ToLower(strings.TrimSpace(name))
	if want == "" {
		return -1, nil
	}
	for i := range g.Members {
		if strings.ToLower(strings.TrimSpace(g.Members[i].Name)) == want {
			return i, &g.Members[i]
		}
	}
	return -1, nil
}

func (g *Guild) GradeName(grade byte) string {
	if int(grade) < len(g.GradeNames) && g.GradeNames[grade] != "" {
		return g.GradeNames[grade]
	}
	if int(grade) < len(DefaultGuildGradeNames) {
		return DefaultGuildGradeNames[grade]
	}
	return "普通成员"
}

func (g *Guild) ExpMax() uint32 {
	lv := uint32(g.Level)
	if lv == 0 {
		lv = 1
	}
	return lv * 1000
}

func guildKey(id uint32) string { return strconv.FormatUint(uint64(id), 10) }

func nextGuildID(tx *db100.Tx) (uint32, error) {
	cur := readSeq(tx, guildSeqName)
	if cur < guildMinCustomID {
		cur = guildMinCustomID
	}
	cur++
	if err := tx.Put(seqTable, seqKey(guildSeqName), cur); err != nil {
		return 0, err
	}
	return uint32(cur), nil
}

func (s *Store) ensureGuildSeqLocked(tx *db100.Tx) error {
	if readSeq(tx, guildSeqName) < guildMinCustomID {
		return tx.Put(seqTable, seqKey(guildSeqName), guildMinCustomID)
	}
	return nil
}

func cloneGuild(g Guild) Guild {
	out := g
	if g.Members != nil {
		out.Members = append([]GuildMember(nil), g.Members...)
	}
	if g.JoinRequests != nil {
		out.JoinRequests = append([]GuildJoinRequest(nil), g.JoinRequests...)
	}
	if g.ActiveContents != nil {
		out.ActiveContents = append([]GuildActiveContent(nil), g.ActiveContents...)
	}
	if g.Cargo != nil {
		out.Cargo = make([]GuildCargoItem, len(g.Cargo))
		for i, it := range g.Cargo {
			cp := it
			if len(it.EquipJSON) > 0 {
				cp.EquipJSON = append(json.RawMessage(nil), it.EquipJSON...)
			}
			out.Cargo[i] = cp
		}
	}
	if g.CargoLogs != nil {
		out.CargoLogs = append([]GuildCargoLog(nil), g.CargoLogs...)
	}
	if g.MileageLogs != nil {
		out.MileageLogs = append([]GuildMileageLog(nil), g.MileageLogs...)
	}
	if g.BoardPosts != nil {
		out.BoardPosts = append([]GuildBoardPost(nil), g.BoardPosts...)
	}
	if g.RecentChat != nil {
		out.RecentChat = append([]string(nil), g.RecentChat...)
	}
	return out
}

func defaultAIGuildSeeds(now uint32) []Guild {
	return []Guild{
		{
			ID:               1,
			Name:             "阿拉德先锋",
			Level:            25,
			MaxMembers:       100,
			Exp:              4500,
			Fund:             8500000,
			Mileage:          25000,
			Score:            128500,
			Mark:             0x00010002,
			Notice:           "欢迎加入阿拉德先锋！每日副本组队欢迎参与。",
			PromoteMsg:       "活跃PVE公会 | Lv.25 | 自动加入",
			JoinMode:         0,
			RecommendChannel: 1,
			AgitLevel:        3,
			HasAgit:          true,
			CreateUnix:       now - 86400*180,
			IsAI:             true,
			GradeNames:       DefaultGuildGradeNames,
			GradePerms:       DefaultGuildGradePerms,
			CargoCapacity:    32,
			Members: []GuildMember{
				{CharID: -1001, Name: "先锋雷克斯", Job: 0, GrowType: 1, Level: 100, Grade: 0, Online: true, IsAI: true, LastLoginUnix: now, JoinedAtUnix: now - 86400*180, TotalPoint: 42000, WeekPoint: 3200, TodayPoint: 200, Memo: "公会会长"},
				{CharID: -1002, Name: "剑舞塞拉", Job: 11, GrowType: 2, Level: 100, Grade: 1, Online: true, IsAI: true, LastLoginUnix: now, JoinedAtUnix: now - 86400*160, TotalPoint: 31000, WeekPoint: 2400, TodayPoint: 150, Memo: "攻坚队长"},
				{CharID: -1003, Name: "秘法莉娅", Job: 3, GrowType: 1, Level: 98, Grade: 2, Online: true, IsAI: true, LastLoginUnix: now, JoinedAtUnix: now - 86400*120, TotalPoint: 21500, WeekPoint: 1800, TodayPoint: 120},
				{CharID: -1004, Name: "铁壁克莱德", Job: 4, GrowType: 1, Level: 95, Grade: 3, Online: false, IsAI: true, LastLoginUnix: now - 3600, JoinedAtUnix: now - 86400*90, TotalPoint: 14000, WeekPoint: 950, TodayPoint: 0},
			},
			RecentChat: []string{"[先锋雷克斯] 欢迎大家，一起组队刷每日副本吧！"},
		},
		{
			ID:               2,
			Name:             "白银之冠",
			Level:            20,
			MaxMembers:       100,
			Exp:              2200,
			Fund:             5200000,
			Mileage:          18000,
			Score:            94200,
			Mark:             0x00030005,
			Notice:           "休闲有爱公会，公会福利每日刷新！",
			PromoteMsg:       "友好休闲公会 | Lv.20 | 每日福利",
			JoinMode:         0,
			RecommendChannel: 1,
			AgitLevel:        2,
			HasAgit:          true,
			CreateUnix:       now - 86400*140,
			IsAI:             true,
			GradeNames:       DefaultGuildGradeNames,
			GradePerms:       DefaultGuildGradePerms,
			CargoCapacity:    16,
			Members: []GuildMember{
				{CharID: -2001, Name: "银冠艾莉亚", Job: 12, GrowType: 1, Level: 100, Grade: 0, Online: true, IsAI: true, LastLoginUnix: now, JoinedAtUnix: now - 86400*140, TotalPoint: 36000, WeekPoint: 2600, TodayPoint: 180, Memo: "会长"},
				{CharID: -2002, Name: "神枪凯伊", Job: 2, GrowType: 2, Level: 96, Grade: 1, Online: true, IsAI: true, LastLoginUnix: now, JoinedAtUnix: now - 86400*100, TotalPoint: 24000, WeekPoint: 1700, TodayPoint: 110},
				{CharID: -2003, Name: "暗影妮克斯", Job: 6, GrowType: 1, Level: 92, Grade: 3, Online: true, IsAI: true, LastLoginUnix: now, JoinedAtUnix: now - 86400*70, TotalPoint: 12800, WeekPoint: 820, TodayPoint: 60},
			},
			RecentChat: []string{"[银冠艾莉亚] 公会福利增益已刷新！"},
		},
		{
			ID:               3,
			Name:             "破晓之刃",
			Level:            16,
			MaxMembers:       100,
			Exp:              1800,
			Fund:             3100000,
			Mileage:          12000,
			Score:            68400,
			Mark:             0x00040007,
			Notice:           "升级与副本组队互助公会。",
			PromoteMsg:       "萌新友好 | Lv.16 | 自动加入",
			JoinMode:         0,
			RecommendChannel: 1,
			AgitLevel:        1,
			HasAgit:          true,
			CreateUnix:       now - 86400*100,
			IsAI:             true,
			GradeNames:       DefaultGuildGradeNames,
			GradePerms:       DefaultGuildGradePerms,
			CargoCapacity:    16,
			Members: []GuildMember{
				{CharID: -3001, Name: "破晓索尔", Job: 14, GrowType: 1, Level: 99, Grade: 0, Online: true, IsAI: true, LastLoginUnix: now, JoinedAtUnix: now - 86400*100, TotalPoint: 26500, WeekPoint: 1900, TodayPoint: 130},
				{CharID: -3002, Name: "斗神托拉", Job: 7, GrowType: 2, Level: 94, Grade: 1, Online: true, IsAI: true, LastLoginUnix: now, JoinedAtUnix: now - 86400*80, TotalPoint: 18400, WeekPoint: 1200, TodayPoint: 90},
				{CharID: -3003, Name: "枪魂泽德", Job: 13, GrowType: 1, Level: 88, Grade: 3, Online: false, IsAI: true, LastLoginUnix: now - 7200, JoinedAtUnix: now - 86400*50, TotalPoint: 9100, WeekPoint: 600, TodayPoint: 0},
			},
			RecentChat: []string{"[破晓索尔] 随时欢迎组队做任务！"},
		},
		{
			ID:               4,
			Name:             "风暴守望",
			Level:            12,
			MaxMembers:       100,
			Exp:              900,
			Fund:             1800000,
			Mileage:          8500,
			Score:            41200,
			Mark:             0x00020009,
			Notice:           "单刷与组队冒险家集结地。",
			PromoteMsg:       "轻松活跃 | Lv.12 | 自动加入",
			JoinMode:         0,
			RecommendChannel: 1,
			AgitLevel:        1,
			HasAgit:          false,
			CreateUnix:       now - 86400*60,
			IsAI:             true,
			GradeNames:       DefaultGuildGradeNames,
			GradePerms:       DefaultGuildGradePerms,
			CargoCapacity:    8,
			Members: []GuildMember{
				{CharID: -4001, Name: "风暴维克斯", Job: 15, GrowType: 1, Level: 95, Grade: 0, Online: true, IsAI: true, LastLoginUnix: now, JoinedAtUnix: now - 86400*60, TotalPoint: 17500, WeekPoint: 1350, TodayPoint: 100},
				{CharID: -4002, Name: "寒霜米娜", Job: 8, GrowType: 2, Level: 86, Grade: 2, Online: true, IsAI: true, LastLoginUnix: now, JoinedAtUnix: now - 86400*40, TotalPoint: 10200, WeekPoint: 780, TodayPoint: 50},
			},
			RecentChat: []string{"[风暴维克斯] 欢迎加入风暴守望轻松刷图！"},
		},
	}
}

var legacyAIGuildNames = map[uint32]string{
	1: "AradVanguard",
	2: "SilverCrown",
	3: "DawnBreakers",
	4: "StormWatch",
}

// EnsureDefaultAIGuilds idempotently seeds AI guilds ID 1..4 so players can always
// browse, search, rank, and auto-join active guilds even in single-player mode.
// Legacy English AI guild seeds are transparently migrated to Chinese while
// preserving real player members and mutable guild state (fund, exp, cargo, etc.).
func (s *Store) EnsureDefaultAIGuilds(ctx context.Context) error {
	if s == nil || s.db == nil {
		return nil
	}
	now := uint32(time.Now().Unix())
	return s.db.Mutate(func(tx *db100.Tx) error {
		if err := s.ensureGuildSeqLocked(tx); err != nil {
			return err
		}
		for _, seed := range defaultAIGuildSeeds(now) {
			raw, ok := tx.Raw(guildTable, guildKey(seed.ID))
			if !ok {
				if err := tx.Put(guildTable, guildKey(seed.ID), seed); err != nil {
					return err
				}
				continue
			}
			var existing Guild
			if err := json.Unmarshal(raw, &existing); err != nil {
				continue
			}
			dirty := false
			if existing.CreateUnix == 0 {
				existing.CreateUnix = seed.CreateUnix
				dirty = true
			}
			if existing.IsAI && existing.Name == legacyAIGuildNames[seed.ID] {
				existing.Name = seed.Name
				existing.Notice = seed.Notice
				existing.PromoteMsg = seed.PromoteMsg
				existing.GradeNames = seed.GradeNames
				existing.RecentChat = seed.RecentChat
				seedMembers := make(map[int64]GuildMember, len(seed.Members))
				for _, sm := range seed.Members {
					seedMembers[sm.CharID] = sm
				}
				for i := range existing.Members {
					if sm, match := seedMembers[existing.Members[i].CharID]; match && existing.Members[i].IsAI {
						existing.Members[i].Name = sm.Name
						if sm.Memo != "" {
							existing.Members[i].Memo = sm.Memo
						}
					}
				}
				dirty = true
			}
			if dirty {
				if err := tx.Put(guildTable, guildKey(seed.ID), existing); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (s *Store) GetGuild(ctx context.Context, guildID uint32) (Guild, bool, error) {
	if s == nil || s.db == nil || guildID == 0 {
		return Guild{}, false, nil
	}
	var g Guild
	ok, err := s.db.Get(guildTable, guildKey(guildID), &g)
	if err != nil || !ok {
		return Guild{}, false, err
	}
	return g, true, nil
}

func (s *Store) GetGuildByName(ctx context.Context, name string) (Guild, bool, error) {
	if s == nil || s.db == nil {
		return Guild{}, false, nil
	}
	want := strings.ToLower(strings.TrimSpace(name))
	if want == "" {
		return Guild{}, false, nil
	}
	var found Guild
	ok := false
	s.db.Each(guildTable, func(_ string, raw json.RawMessage) bool {
		var g Guild
		if json.Unmarshal(raw, &g) == nil && strings.ToLower(strings.TrimSpace(g.Name)) == want {
			found = g
			ok = true
			return false
		}
		return true
	})
	return found, ok, nil
}

func (s *Store) GetGuildByChar(ctx context.Context, charID int64) (Guild, GuildMember, bool, error) {
	if s == nil || s.db == nil || charID == 0 {
		return Guild{}, GuildMember{}, false, nil
	}
	var found Guild
	var member GuildMember
	ok := false
	s.db.Each(guildTable, func(_ string, raw json.RawMessage) bool {
		var g Guild
		if json.Unmarshal(raw, &g) != nil {
			return true
		}
		if _, m := g.FindMember(charID); m != nil {
			found = g
			member = *m
			ok = true
			return false
		}
		return true
	})
	return found, member, ok, nil
}

func (s *Store) ListGuilds(ctx context.Context) []Guild {
	if s == nil || s.db == nil {
		return nil
	}
	var out []Guild
	s.db.Each(guildTable, func(_ string, raw json.RawMessage) bool {
		var g Guild
		if json.Unmarshal(raw, &g) == nil && g.ID > 0 {
			out = append(out, g)
		}
		return true
	})
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		if out[i].Level != out[j].Level {
			return out[i].Level > out[j].Level
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (s *Store) ListAccountGuilds(ctx context.Context, accountID int64) []struct {
	CharName  string
	GuildName string
	Grade     byte
} {
	if s == nil || s.db == nil || accountID <= 0 {
		return nil
	}
	var out []struct {
		CharName  string
		GuildName string
		Grade     byte
	}
	for _, g := range s.ListGuilds(ctx) {
		for _, m := range g.Members {
			if m.AccountID == accountID {
				out = append(out, struct {
					CharName  string
					GuildName string
					Grade     byte
				}{
					CharName:  m.Name,
					GuildName: g.Name,
					Grade:     m.Grade,
				})
			}
		}
	}
	return out
}

func (s *Store) ListAccountGuildDetails(ctx context.Context, accountID int64) ([]Guild, []AccountGuildSummary) {
	if s == nil || s.db == nil || accountID <= 0 {
		return nil, nil
	}
	seen := make(map[uint32]bool)
	var guilds []Guild
	var chars []AccountGuildSummary
	for _, g := range s.ListGuilds(ctx) {
		for _, m := range g.Members {
			if m.AccountID == accountID {
				if !seen[g.ID] {
					seen[g.ID] = true
					guilds = append(guilds, g)
				}
				chars = append(chars, AccountGuildSummary{
					GuildID:   g.ID,
					CharName:  m.Name,
					GuildName: g.Name,
					Grade:     m.Grade,
				})
			}
		}
	}
	return guilds, chars
}

// ActiveGuildExpBonusPct returns the active guild EXP bonus percentage (Type == 1)
// for charID at time now. Returns 0 if not in a guild or no EXP buff is active.
func (s *Store) ActiveGuildExpBonusPct(ctx context.Context, charID int64, now time.Time) uint32 {
	if s == nil || s.db == nil || charID == 0 {
		return 0
	}
	g, _, ok, err := s.GetGuildByChar(ctx, charID)
	if err != nil || !ok {
		return 0
	}
	nowUnix := uint32(now.Unix())
	var bonus uint32
	for _, c := range g.ActiveContents {
		if c.Type == 1 && (c.ExpireUnix == 0 || c.ExpireUnix > nowUnix) {
			if 10 > bonus {
				bonus = 10
			}
		}
	}
	return bonus
}

func (s *Store) SaveGuild(ctx context.Context, g Guild) error {
	if s == nil || s.db == nil || g.ID == 0 {
		return ErrGuildNotFound
	}
	return s.db.Put(guildTable, guildKey(g.ID), cloneGuild(g))
}

func (s *Store) DeleteGuild(ctx context.Context, guildID uint32) error {
	if s == nil || s.db == nil || guildID == 0 {
		return ErrGuildNotFound
	}
	return s.db.Mutate(func(tx *db100.Tx) error {
		var g Guild
		ok, err := tx.Get(guildTable, guildKey(guildID), &g)
		if err != nil {
			return err
		}
		if !ok {
			return ErrGuildNotFound
		}
		if g.IsAI {
			return ErrGuildProtected
		}
		tx.Delete(guildTable, guildKey(guildID))
		return nil
	})
}

func (s *Store) CreateGuild(ctx context.Context, owner GuildMember, name, promoteMsg string) (Guild, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Guild{}, errors.New("guild name cannot be empty")
	}
	if len(name) > 0x31 {
		name = name[:0x31]
	}
	promoteMsg = strings.TrimSpace(promoteMsg)
	now := uint32(time.Now().Unix())
	today := time.Now().Format("2006-01-02")
	var created Guild
	err := s.db.Mutate(func(tx *db100.Tx) error {
		if err := s.ensureGuildSeqLocked(tx); err != nil {
			return err
		}
		want := strings.ToLower(name)
		for _, key := range tx.Keys(guildTable) {
			var g Guild
			if ok, err := tx.Get(guildTable, key, &g); err != nil || !ok {
				continue
			}
			if strings.ToLower(strings.TrimSpace(g.Name)) == want {
				return ErrGuildNameExists
			}
			if _, m := g.FindMember(owner.CharID); m != nil {
				return ErrAlreadyInGuild
			}
		}
		id, err := nextGuildID(tx)
		if err != nil {
			return err
		}
		owner.Grade = 0
		owner.Online = true
		owner.LastLoginUnix = now
		owner.JoinedAtUnix = now
		owner.LastAttendDay = today
		owner.Coins = 10
		owner.TotalPoint = 50
		owner.WeekPoint = 50
		owner.TodayPoint = 50
		owner.LastPointDay = today
		created = Guild{
			ID:               id,
			Name:             name,
			Level:            1,
			MaxMembers:       GuildDefaultMaxMember,
			Fund:             GuildCreateCostGold,
			Mileage:          5000,
			Score:            100,
			Notice:           "欢迎加入 " + name + "！",
			PromoteMsg:       promoteMsg,
			JoinMode:         0,
			RecommendChannel: 1,
			CreateUnix:       now,
			GradeNames:       DefaultGuildGradeNames,
			GradePerms:       DefaultGuildGradePerms,
			CargoCapacity:    8,
			Members:          []GuildMember{owner},
		}
		return tx.Put(guildTable, guildKey(created.ID), created)
	})
	return created, err
}

func (s *Store) JoinGuild(ctx context.Context, guildID uint32, member GuildMember) (Guild, error) {
	now := uint32(time.Now().Unix())
	today := time.Now().Format("2006-01-02")
	var updated Guild
	err := s.db.Mutate(func(tx *db100.Tx) error {
		// Ensure character is not already in any guild and remove stale pending requests.
		for _, key := range tx.Keys(guildTable) {
			var g Guild
			if ok, err := tx.Get(guildTable, key, &g); err != nil || !ok {
				continue
			}
			if _, m := g.FindMember(member.CharID); m != nil {
				return ErrAlreadyInGuild
			}
			if len(g.JoinRequests) > 0 {
				filtered := g.JoinRequests[:0]
				changed := false
				for _, r := range g.JoinRequests {
					if r.CharID == member.CharID {
						changed = true
						continue
					}
					filtered = append(filtered, r)
				}
				if changed {
					g.JoinRequests = filtered
					if err := tx.Put(guildTable, key, g); err != nil {
						return err
					}
				}
			}
		}
		var target Guild
		ok, err := tx.Get(guildTable, guildKey(guildID), &target)
		if err != nil {
			return err
		}
		if !ok {
			return ErrGuildNotFound
		}
		maxM := int(target.MaxMembers)
		if maxM <= 0 {
			maxM = int(GuildDefaultMaxMember)
		}
		if len(target.Members) >= maxM {
			return ErrGuildFull
		}
		if member.Grade == 0 {
			member.Grade = 4 // Newbie on join
		}
		member.Online = true
		member.LastLoginUnix = now
		member.JoinedAtUnix = now
		member.LastAttendDay = today
		if member.TotalPoint == 0 {
			member.TotalPoint = 50
			member.WeekPoint = 50
			member.TodayPoint = 50
			member.LastPointDay = today
		}
		target.Members = append(target.Members, member)
		target.Score += 50
		if err := tx.Put(guildTable, guildKey(target.ID), target); err != nil {
			return err
		}
		updated = target
		return nil
	})
	return updated, err
}

// LeaveGuild removes charID from guildID. If the Guild Master leaves and others
// remain, leadership transfers automatically. Non-AI empty guilds are deleted.
func (s *Store) LeaveGuild(ctx context.Context, guildID uint32, charID int64) (Guild, GuildMember, bool, error) {
	var updated Guild
	var removed GuildMember
	deleted := false
	err := s.db.Mutate(func(tx *db100.Tx) error {
		var g Guild
		ok, err := tx.Get(guildTable, guildKey(guildID), &g)
		if err != nil {
			return err
		}
		if !ok {
			return ErrGuildNotFound
		}
		idx, m := g.FindMember(charID)
		if idx < 0 || m == nil {
			return ErrNotInGuild
		}
		removed = *m
		g.Members = append(g.Members[:idx], g.Members[idx+1:]...)
		if len(g.Members) == 0 && !g.IsAI {
			tx.Delete(guildTable, guildKey(g.ID))
			deleted = true
			updated = g
			return nil
		}
		if removed.Grade == 0 && len(g.Members) > 0 {
			best := 0
			for i := 1; i < len(g.Members); i++ {
				if g.Members[i].Grade < g.Members[best].Grade ||
					(g.Members[i].Grade == g.Members[best].Grade && !g.Members[i].IsAI && g.Members[best].IsAI) {
					best = i
				}
			}
			g.Members[best].Grade = 0
		}
		if err := tx.Put(guildTable, guildKey(g.ID), g); err != nil {
			return err
		}
		updated = g
		return nil
	})
	return updated, removed, deleted, err
}

func (s *Store) AddJoinRequest(ctx context.Context, guildID uint32, req GuildJoinRequest) (Guild, error) {
	var updated Guild
	err := s.db.Mutate(func(tx *db100.Tx) error {
		var g Guild
		ok, err := tx.Get(guildTable, guildKey(guildID), &g)
		if err != nil {
			return err
		}
		if !ok {
			return ErrGuildNotFound
		}
		for i := range g.JoinRequests {
			if g.JoinRequests[i].CharID == req.CharID {
				g.JoinRequests[i] = req
				if err := tx.Put(guildTable, guildKey(g.ID), g); err != nil {
					return err
				}
				updated = g
				return nil
			}
		}
		g.JoinRequests = append(g.JoinRequests, req)
		if err := tx.Put(guildTable, guildKey(g.ID), g); err != nil {
			return err
		}
		updated = g
		return nil
	})
	return updated, err
}

func (s *Store) RemoveJoinRequest(ctx context.Context, guildID uint32, charID int64) (Guild, GuildJoinRequest, bool, error) {
	var updated Guild
	var removed GuildJoinRequest
	found := false
	err := s.db.Mutate(func(tx *db100.Tx) error {
		var g Guild
		ok, err := tx.Get(guildTable, guildKey(guildID), &g)
		if err != nil {
			return err
		}
		if !ok {
			return ErrGuildNotFound
		}
		for i, r := range g.JoinRequests {
			if r.CharID == charID {
				removed = r
				found = true
				g.JoinRequests = append(g.JoinRequests[:i], g.JoinRequests[i+1:]...)
				break
			}
		}
		if found {
			if err := tx.Put(guildTable, guildKey(g.ID), g); err != nil {
				return err
			}
		}
		updated = g
		return nil
	})
	return updated, removed, found, err
}

func (s *Store) PendingJoinGuildForChar(ctx context.Context, charID int64) (Guild, bool, error) {
	if s == nil || s.db == nil || charID == 0 {
		return Guild{}, false, nil
	}
	var found Guild
	ok := false
	s.db.Each(guildTable, func(_ string, raw json.RawMessage) bool {
		var g Guild
		if json.Unmarshal(raw, &g) != nil {
			return true
		}
		for _, r := range g.JoinRequests {
			if r.CharID == charID {
				found = g
				ok = true
				return false
			}
		}
		return true
	})
	return found, ok, nil
}

// UpdateMemberSnapshot updates the member's live snapshot and records daily attendance.
func (s *Store) UpdateMemberSnapshot(ctx context.Context, charID int64, name string, job, growType, secGrow, level byte, online bool, dayKey string) (Guild, GuildMember, bool, error) {
	var updated Guild
	var member GuildMember
	found := false
	now := uint32(time.Now().Unix())
	err := s.db.Mutate(func(tx *db100.Tx) error {
		for _, key := range tx.Keys(guildTable) {
			var g Guild
			if ok, err := tx.Get(guildTable, key, &g); err != nil || !ok {
				continue
			}
			_, m := g.FindMember(charID)
			if m == nil {
				continue
			}
			found = true
			if name != "" {
				m.Name = name
			}
			m.Job = job
			m.GrowType = growType
			m.SecGrow = secGrow
			if level > 0 {
				m.Level = level
			}
			m.Online = online
			m.LastLoginUnix = now
			if dayKey != "" && m.LastPointDay != dayKey {
				m.TodayPoint = 0
				m.LastPointDay = dayKey
			}
			if online && dayKey != "" && m.LastAttendDay != dayKey {
				m.LastAttendDay = dayKey
				m.Coins += 10
				m.TotalPoint += 50
				m.WeekPoint += 50
				m.TodayPoint += 50
				g.Mileage += 100
				g.Score += 50
			}
			member = *m
			if err := tx.Put(guildTable, key, g); err != nil {
				return err
			}
			updated = g
			return nil
		}
		return nil
	})
	return updated, member, found, err
}

// RecordDailyAttendance credits daily login rewards once per dayKey.
func (s *Store) RecordDailyAttendance(ctx context.Context, guildID uint32, charID int64, dayKey string) (Guild, GuildMember, bool, error) {
	var updated Guild
	var member GuildMember
	awarded := false
	err := s.db.Mutate(func(tx *db100.Tx) error {
		var g Guild
		ok, err := tx.Get(guildTable, guildKey(guildID), &g)
		if err != nil || !ok {
			return err
		}
		_, m := g.FindMember(charID)
		if m == nil {
			return ErrNotInGuild
		}
		if m.LastAttendDay != dayKey {
			m.LastAttendDay = dayKey
			m.Coins += 10
			m.TotalPoint += 50
			m.WeekPoint += 50
			m.TodayPoint += 50
			g.Mileage += 100
			g.Score += 50
			awarded = true
			if err := tx.Put(guildTable, guildKey(g.ID), g); err != nil {
				return err
			}
		}
		updated = g
		member = *m
		return nil
	})
	return updated, member, awarded, err
}

// AddGuildDungeonReward awards guild mileage, EXP, and member coins on dungeon clear
// and auto-levels the guild up to GuildMaxLevel when EXP crosses level*1000.
func (s *Store) AddGuildDungeonReward(ctx context.Context, charID int64, mileageDelta, expDelta, coinDelta uint32) (Guild, GuildMember, bool, error) {
	if s == nil || s.db == nil || charID == 0 {
		return Guild{}, GuildMember{}, false, nil
	}
	dayKey := time.Now().Format("2006-01-02")
	var updated Guild
	var member GuildMember
	found := false
	err := s.db.Mutate(func(tx *db100.Tx) error {
		for _, key := range tx.Keys(guildTable) {
			var g Guild
			if ok, err := tx.Get(guildTable, key, &g); err != nil || !ok {
				continue
			}
			_, m := g.FindMember(charID)
			if m == nil {
				continue
			}
			found = true
			if m.LastPointDay != dayKey {
				m.TodayPoint = 0
				m.LastPointDay = dayKey
			}
			g.Mileage += mileageDelta
			g.Exp += expDelta
			g.Score += mileageDelta + coinDelta
			m.Coins += coinDelta
			m.TotalPoint += mileageDelta
			m.WeekPoint += mileageDelta
			m.TodayPoint += mileageDelta
			for g.Level < GuildMaxLevel && g.Exp >= g.ExpMax() {
				g.Exp -= g.ExpMax()
				g.Level++
			}
			if g.Level >= GuildMaxLevel {
				g.Level = GuildMaxLevel
			}
			member = *m
			if err := tx.Put(guildTable, key, g); err != nil {
				return err
			}
			updated = g
			return nil
		}
		return nil
	})
	return updated, member, found, err
}

func appendCargoLog(g *Guild, action byte, itemID, amount uint32, charName string) {
	g.CargoLogs = append(g.CargoLogs, GuildCargoLog{
		Action:    action,
		ItemID:    itemID,
		Amount:    amount,
		Timestamp: uint32(time.Now().Unix()),
		CharName:  charName,
	})
	if len(g.CargoLogs) > 50 {
		g.CargoLogs = g.CargoLogs[len(g.CargoLogs)-50:]
	}
}

func AppendMileageLog(g *Guild, charName string, action byte, contentID, mileageDelta uint32) {
	if g == nil {
		return
	}
	g.MileageLogs = append(g.MileageLogs, GuildMileageLog{
		Timestamp:    uint32(time.Now().Unix()),
		CharName:     charName,
		Action:       action,
		ContentID:    contentID,
		MileageDelta: mileageDelta,
	})
	if len(g.MileageLogs) > 50 {
		g.MileageLogs = g.MileageLogs[len(g.MileageLogs)-50:]
	}
}

func (g *Guild) findCargoSlot(slot uint16) int {
	for i := range g.Cargo {
		if g.Cargo[i].Slot == slot {
			return i
		}
	}
	return -1
}

func (g *Guild) firstFreeCargoSlot() (uint16, bool) {
	capU := g.CargoCapacity
	if capU == 0 {
		capU = 8
	}
	used := make(map[uint16]bool, len(g.Cargo))
	for _, it := range g.Cargo {
		used[it.Slot] = true
	}
	for sl := uint16(0); uint32(sl) < capU; sl++ {
		if !used[sl] {
			return sl, true
		}
	}
	return 0, false
}

func (g *Guild) resolveCargoPushSlot(template uint32, isEquip bool, preferredSlot uint16) (uint16, bool, error) {
	capU := g.CargoCapacity
	if capU == 0 {
		capU = 8
	}
	slot := preferredSlot
	if uint32(slot) >= capU {
		free, has := g.firstFreeCargoSlot()
		if !has {
			return 0, false, ErrGuildCargoFull
		}
		return free, false, nil
	}
	if idx := g.findCargoSlot(slot); idx >= 0 {
		if !isEquip && len(g.Cargo[idx].EquipJSON) == 0 && g.Cargo[idx].Template == template {
			return slot, true, nil
		}
		free, has := g.firstFreeCargoSlot()
		if !has {
			return 0, false, ErrGuildCargoFull
		}
		return free, false, nil
	}
	return slot, false, nil
}

func (s *Store) GuildCargoCanPush(ctx context.Context, guildID uint32, template uint32, isEquip bool, preferredSlot uint16) (uint16, error) {
	g, ok, err := s.GetGuild(ctx, guildID)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, ErrGuildNotFound
	}
	slot, _, err := g.resolveCargoPushSlot(template, isEquip, preferredSlot)
	return slot, err
}

func (s *Store) GuildCargoPush(ctx context.Context, guildID uint32, charName string, template, amount uint32, preferredSlot uint16) (Guild, uint16, error) {
	return s.GuildCargoPushItem(ctx, guildID, charName, template, amount, preferredSlot, nil)
}

func (s *Store) GuildCargoPushItem(ctx context.Context, guildID uint32, charName string, template, amount uint32, preferredSlot uint16, equipJSON json.RawMessage) (Guild, uint16, error) {
	isEquip := len(equipJSON) > 0 && string(equipJSON) != "null"
	if isEquip {
		amount = 1
	} else if amount == 0 {
		amount = 1
	}
	var updated Guild
	var outSlot uint16
	err := s.db.Mutate(func(tx *db100.Tx) error {
		var g Guild
		ok, err := tx.Get(guildTable, guildKey(guildID), &g)
		if err != nil {
			return err
		}
		if !ok {
			return ErrGuildNotFound
		}
		if g.CargoCapacity == 0 {
			g.CargoCapacity = 8
		}
		slot, stack, err := g.resolveCargoPushSlot(template, isEquip, preferredSlot)
		if err != nil {
			return err
		}
		if stack {
			if idx := g.findCargoSlot(slot); idx >= 0 {
				g.Cargo[idx].Amount += amount
			}
		} else {
			item := GuildCargoItem{Slot: slot, Template: template, Amount: amount}
			if isEquip {
				item.EquipJSON = append(json.RawMessage(nil), equipJSON...)
			}
			g.Cargo = append(g.Cargo, item)
		}
		outSlot = slot
		appendCargoLog(&g, 1, template, amount, charName)
		if err := tx.Put(guildTable, guildKey(g.ID), g); err != nil {
			return err
		}
		updated = g
		return nil
	})
	return updated, outSlot, err
}

func (s *Store) GuildCargoPop(ctx context.Context, guildID uint32, charName string, slot uint16, amount uint32) (Guild, GuildCargoItem, error) {
	var updated Guild
	var popped GuildCargoItem
	err := s.db.Mutate(func(tx *db100.Tx) error {
		var g Guild
		ok, err := tx.Get(guildTable, guildKey(guildID), &g)
		if err != nil {
			return err
		}
		if !ok {
			return ErrGuildNotFound
		}
		idx := g.findCargoSlot(slot)
		if idx < 0 {
			return ErrGuildCargoEmpty
		}
		item := g.Cargo[idx]
		take := amount
		if len(item.EquipJSON) > 0 || take == 0 || take > item.Amount {
			take = item.Amount
		}
		popped = GuildCargoItem{
			Slot:     slot,
			Template: item.Template,
			Amount:   take,
		}
		if len(item.EquipJSON) > 0 {
			popped.EquipJSON = append(json.RawMessage(nil), item.EquipJSON...)
		}
		if take >= item.Amount {
			g.Cargo = append(g.Cargo[:idx], g.Cargo[idx+1:]...)
		} else {
			g.Cargo[idx].Amount -= take
		}
		appendCargoLog(&g, 2, popped.Template, popped.Amount, charName)
		if err := tx.Put(guildTable, guildKey(g.ID), g); err != nil {
			return err
		}
		updated = g
		return nil
	})
	return updated, popped, err
}

func (s *Store) GuildCargoMove(ctx context.Context, guildID uint32, charName string, srcSlot, dstSlot uint16) (Guild, error) {
	var updated Guild
	err := s.db.Mutate(func(tx *db100.Tx) error {
		var g Guild
		ok, err := tx.Get(guildTable, guildKey(guildID), &g)
		if err != nil {
			return err
		}
		if !ok {
			return ErrGuildNotFound
		}
		capU := g.CargoCapacity
		if capU == 0 {
			capU = 8
		}
		if uint32(dstSlot) >= capU {
			return fmt.Errorf("invalid cargo destination slot %d", dstSlot)
		}
		si := g.findCargoSlot(srcSlot)
		if si < 0 {
			return ErrGuildCargoEmpty
		}
		di := g.findCargoSlot(dstSlot)
		if di >= 0 {
			g.Cargo[si].Slot, g.Cargo[di].Slot = dstSlot, srcSlot
		} else {
			g.Cargo[si].Slot = dstSlot
		}
		appendCargoLog(&g, 3, g.Cargo[si].Template, g.Cargo[si].Amount, charName)
		if err := tx.Put(guildTable, guildKey(g.ID), g); err != nil {
			return err
		}
		updated = g
		return nil
	})
	return updated, err
}

func GuildCargoUpgradeCost(currentCap uint32) (uint32, uint32, bool) {
	switch {
	case currentCap < 8:
		return 8, 50000, true
	case currentCap < 16:
		return 16, 100000, true
	case currentCap < 32:
		return 32, 200000, true
	case currentCap < GuildCargoMaxCap:
		return GuildCargoMaxCap, 500000, true
	default:
		return GuildCargoMaxCap, 0, false
	}
}

func (s *Store) GuildCargoUpgrade(ctx context.Context, guildID uint32, charName string) (Guild, error) {
	var updated Guild
	err := s.db.Mutate(func(tx *db100.Tx) error {
		var g Guild
		ok, err := tx.Get(guildTable, guildKey(guildID), &g)
		if err != nil {
			return err
		}
		if !ok {
			return ErrGuildNotFound
		}
		nextCap, cost, okUpg := GuildCargoUpgradeCost(g.CargoCapacity)
		if !okUpg {
			return ErrGuildCargoMax
		}
		if g.Fund < cost {
			return ErrGuildInsufficient
		}
		g.Fund -= cost
		g.CargoCapacity = nextCap
		appendCargoLog(&g, 4, 0, nextCap, charName)
		if err := tx.Put(guildTable, guildKey(g.ID), g); err != nil {
			return err
		}
		updated = g
		return nil
	})
	return updated, err
}

func (s *Store) AddGuildBoardPost(ctx context.Context, guildID uint32, author, title, body string) (Guild, GuildBoardPost, error) {
	var updated Guild
	var created GuildBoardPost
	err := s.db.Mutate(func(tx *db100.Tx) error {
		var g Guild
		ok, err := tx.Get(guildTable, guildKey(guildID), &g)
		if err != nil {
			return err
		}
		if !ok {
			return ErrGuildNotFound
		}
		var maxID uint32
		for _, p := range g.BoardPosts {
			if p.ID > maxID {
				maxID = p.ID
			}
		}
		created = GuildBoardPost{
			ID:        maxID + 1,
			Author:    author,
			Title:     strings.TrimSpace(title),
			Body:      strings.TrimSpace(body),
			Timestamp: uint32(time.Now().Unix()),
		}
		g.BoardPosts = append(g.BoardPosts, created)
		if len(g.BoardPosts) > 50 {
			g.BoardPosts = g.BoardPosts[len(g.BoardPosts)-50:]
		}
		if err := tx.Put(guildTable, guildKey(g.ID), g); err != nil {
			return err
		}
		updated = g
		return nil
	})
	return updated, created, err
}

func (s *Store) DeleteGuildBoardPost(ctx context.Context, guildID, postID uint32, author string, isOfficer bool) (Guild, bool, error) {
	var updated Guild
	deleted := false
	err := s.db.Mutate(func(tx *db100.Tx) error {
		var g Guild
		ok, err := tx.Get(guildTable, guildKey(guildID), &g)
		if err != nil {
			return err
		}
		if !ok {
			return ErrGuildNotFound
		}
		for i, p := range g.BoardPosts {
			if p.ID == postID {
				if !isOfficer && !strings.EqualFold(strings.TrimSpace(p.Author), strings.TrimSpace(author)) {
					return errors.New("permission denied")
				}
				g.BoardPosts = append(g.BoardPosts[:i], g.BoardPosts[i+1:]...)
				deleted = true
				break
			}
		}
		if deleted {
			if err := tx.Put(guildTable, guildKey(g.ID), g); err != nil {
				return err
			}
		}
		updated = g
		return nil
	})
	return updated, deleted, err
}
