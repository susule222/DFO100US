package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
)

const halloweenCalendarXUI = "live/event/kor/2022/1027_halloween/cal.xui"

type halloweenClientCalendar struct {
	start, end time.Time
}

// The local calendar switch is separate from daily/loot code. It requires a
// generated, hash-checked Chinese client candidate and never installs it.
// This proves the selected file on disk, not the file a remote client loaded.
func loadHalloweenClientCalendar(receiptPath string) (halloweenClientCalendar, error) {
	var out halloweenClientCalendar
	receipt, err := os.Open(receiptPath)
	if err != nil {
		return out, err
	}
	defer receipt.Close()
	var rec struct {
		Status       string   `json:"status"`
		CandidateSHA string   `json:"candidate_sha256"`
		Starts       string   `json:"starts"`
		Ends         string   `json:"ends"`
		Installed    bool     `json:"installed"`
		PathsChanged []string `json:"paths_changed"`
		Calendar     struct {
			ID        uint16 `json:"event_id"`
			Popup     string `json:"popup"`
			Preserved bool   `json:"previous_entries_preserved"`
		} `json:"client_calendar"`
		Daily struct {
			Goal       uint32 `json:"kill_goal"`
			DailyReset bool   `json:"daily_reset"`
		} `json:"client_daily_metadata"`
		Chinese struct {
			XUI     int  `json:"xui_count"`
			Frames  int  `json:"frame_count"`
			Actions bool `json:"native_actions_preserved"`
		} `json:"zh_cn"`
		NPCShop struct {
			NPC        uint32 `json:"npc"`
			Shop       uint32 `json:"shop"`
			BodyFrames uint32 `json:"body_frames"`
			StockItems uint32 `json:"stock_items"`
			Portraits  bool   `json:"portraits_checked"`
		} `json:"npc_shop"`
	}
	if err := json.NewDecoder(io.LimitReader(receipt, (1<<20)+1)).Decode(&rec); err != nil {
		return out, err
	}
	if rec.Status != "isolated_assets_only" || rec.Installed || rec.Calendar.ID != protocol.HalloweenForestEventID ||
		rec.Calendar.Popup != halloweenCalendarXUI || !rec.Calendar.Preserved ||
		rec.Daily.Goal != 20 || !rec.Daily.DailyReset || rec.Chinese.XUI != 3 ||
		rec.Chinese.Frames < 107 || !rec.Chinese.Actions ||
		rec.NPCShop.NPC != halloweenShopNPC || rec.NPCShop.Shop != halloweenShopID ||
		rec.NPCShop.StockItems != 10 || rec.NPCShop.BodyFrames != 40 || !rec.NPCShop.Portraits {
		return out, fmt.Errorf("receipt is not a checked Halloween calendar client candidate")
	}
	for _, need := range []string{halloweenCalendarXUI, "event/eventobject.evt", "event/eventlistwindow.evt", "string/event.uv.str"} {
		found := false
		for _, path := range rec.PathsChanged {
			found = found || path == need
		}
		if !found {
			return out, fmt.Errorf("Halloween candidate missing %s", need)
		}
	}
	zone := time.FixedZone("UTC+08", 8*3600)
	out.start, err = time.ParseInLocation(time.DateTime, rec.Starts, zone)
	if err != nil {
		return out, err
	}
	out.end, err = time.ParseInLocation(time.DateTime, rec.Ends, zone)
	if err != nil || !out.start.Before(out.end) || out.start.Year() < 2025 || out.end.Year() >= 2038 {
		return out, fmt.Errorf("invalid Halloween candidate dates")
	}
	want, err := hex.DecodeString(rec.CandidateSHA)
	if err != nil || len(want) != sha256.Size {
		return out, fmt.Errorf("invalid Halloween candidate digest")
	}
	f, err := os.Open(filepath.Join(filepath.Dir(receiptPath), "Script.pvf"))
	if err != nil {
		return out, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 2<<30 {
		return out, fmt.Errorf("invalid Halloween candidate file size")
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, info.Size()+1))
	if err != nil || n != info.Size() || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), rec.CandidateSHA) {
		return out, fmt.Errorf("Halloween candidate hash mismatch")
	}
	return out, nil
}

func (c halloweenClientCalendar) active(pol events.Policy, now time.Time) bool {
	start, end, active := pol.HalloweenForest.ActiveWindow(now)
	return active && !c.start.IsZero() && c.start.Equal(start) && c.end.Equal(end)
}

func (w *worldSession) halloweenCalendarActive(pol events.Policy, now time.Time) bool {
	if w == nil || w.halloween == nil || !w.halloween.dailyCandidate || !w.halloween.clientCalendar.active(pol, now) {
		return false
	}
	_, ok := w.halloweenSeason(now)
	return ok
}
