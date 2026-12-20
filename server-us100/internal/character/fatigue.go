package character

import (
	"context"
	"dfolan/internal/events"
	"dfolan/internal/storage"
	"encoding/json"
	"fmt"
	"os"
	"time"
	_ "time/tzdata"
)

type FatigueRules struct {
	DailyLimit uint16 `json:"daily_limit"`
	RoomCost   uint16 `json:"room_cost"`
	Timezone   string `json:"timezone"`
	ResetHour  int    `json:"reset_hour"`
	Source     string `json:"source"`
}
type FatigueService struct {
	Store      *storage.Store
	Rules      FatigueRules
	Location   *time.Location
	EventsPath string
}

func LoadFatigueService(s *storage.Store, path string) (*FatigueService, error) {
	b, e := os.ReadFile(path)
	if e != nil {
		return nil, e
	}
	var r FatigueRules
	if e = json.Unmarshal(b, &r); e != nil {
		return nil, e
	}
	if r.DailyLimit == 0 || r.ResetHour < 0 || r.ResetHour > 23 || r.Timezone == "" || r.Source == "" {
		return nil, fmt.Errorf("invalid fatigue policy")
	}
	l, e := time.LoadLocation(r.Timezone)
	if e != nil {
		return nil, e
	}
	return &FatigueService{Store: s, Rules: r, Location: l}, nil
}
func (s *FatigueService) Day(now time.Time) string {
	return s.day(now)
}
func (s *FatigueService) day(now time.Time) string {
	local := now.In(s.Location)
	if local.Hour() < s.Rules.ResetHour {
		local = local.AddDate(0, 0, -1)
	}
	return local.Format("2006-01-02")
}
func (s *FatigueService) effectiveLimit(now time.Time) uint16 {
	ev := events.LoadBestEffort(s.EventsPath)
	return ev.EffectiveFatigueLimit(s.Rules.DailyLimit, now)
}
func (s *FatigueService) EffectiveRoomCost(exempt bool) uint16 {
	if exempt {
		return 0
	}
	ev := events.LoadBestEffort(s.EventsPath)
	return ev.EffectiveRoomCost(s.Rules.RoomCost)
}
func (s *FatigueService) State(ctx context.Context, account, id int64, now time.Time) (storage.FatigueState, error) {
	return s.Store.LoadFatigueAt(ctx, account, id, s.day(now), s.effectiveLimit(now), now)
}
func (s *FatigueService) SetExpress(ctx context.Context, account, id int64, enabled bool, now time.Time) (storage.FatigueState, error) {
	return s.Store.SetFatigueExpress(ctx, account, id, s.day(now), s.effectiveLimit(now), enabled, now)
}
func (s *FatigueService) Restore(ctx context.Context, account, id int64, amount uint16, now time.Time) (storage.FatigueState, error) {
	return s.Store.RestoreFatigue(ctx, account, id, s.day(now), s.effectiveLimit(now), amount, now)
}
func (s *FatigueService) EnterRoom(ctx context.Context, account, id int64, run string, room uint32, exempt bool, now time.Time) (storage.FatigueState, bool, error) {
	return s.EnterRoomWithStateUpdate(ctx, account, id, run, room, exempt, now, nil)
}

func (s *FatigueService) EnterRoomWithStateUpdate(ctx context.Context, account, id int64, run string, room uint32, exempt bool, now time.Time, update storage.RoomFatigueStateUpdate) (storage.FatigueState, bool, error) {
	cost := s.EffectiveRoomCost(exempt)
	return s.Store.ConsumeRoomFatigueWithStateUpdate(ctx, account, id, s.day(now), s.effectiveLimit(now), run, room, cost, now, update)
}
