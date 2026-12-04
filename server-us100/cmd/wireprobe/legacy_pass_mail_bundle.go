package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/events"
	"dfolan/internal/storage"
)

// The companion readback checked every distinct reward STK on this PVF
// against the archive. A changed client must be checked again before use.
func legacyPassMailPairedPVF(sha string) bool {
	switch sha {
	case "504840c6afbdbdffc7a07806573b9d6104fc5e385848d49ac74fda2c4d650ac4", // r64
		"74f5250fb3764d38b83c1a3eca8c28043c54e579382e6db7705669333063c2ea": // r68, same 54 attachment STKs
		return true
	}
	return false
}

// loadLegacyPassMailBundle opts into the authored 516/802 attachments only.
// It never activates a pass, enrolls an actor, rebases a season or changes an
// old item's expiration. Original season identifiers use the archive replay
// convention already used for these source outboxes.
func loadLegacyPassMailBundle(dir, source string) ([]storage.LegacyPassFlow, error) {
	f, err := os.Open(filepath.Join(dir, "source-rules.json"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	const want = "ce0561a523efc4373addf3991a798d074cdd6cc0d041a839dd0f553101669967"
	const maxSize = 10 << 20
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() || st.Size() > maxSize {
		return nil, fmt.Errorf("invalid historical pass mail bundle")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != want {
		return nil, fmt.Errorf("historical pass mail rules do not match the audited bundle")
	}
	var data struct {
		Source struct {
			Checksum string `json:"checksum"`
		} `json:"source"`
		Passes map[uint16]catalog.LegacyPassRules           `json:"passes"`
		Items  map[uint16]map[uint32]catalog.LegacyPassItem `json:"pass_items"`
	}
	if err := json.Unmarshal(raw, &data); err != nil || len(source) != 64 || data.Source.Checksum != source {
		return nil, fmt.Errorf("unmatched source for historical pass mail")
	}
	out := make([]storage.LegacyPassFlow, 0, 2)
	for _, spec := range []struct {
		event        uint16
		rows, items  int
		resetWeekday time.Weekday
		resetHour    uint8
	}{{516, 55, 39, time.Thursday, 6}, {802, 80, 19, time.Tuesday, 9}} {
		rules, items := data.Passes[spec.event], data.Items[spec.event]
		start, e1 := time.Parse(time.DateTime, rules.Control.OriginalStart)
		end, e2 := time.Parse(time.DateTime, rules.Control.OriginalEnd)
		season := events.LegacyPassSeason{Event: spec.event, Starts: start, Ends: end, ResetHourUTC: spec.resetHour, WeeklyReset: spec.resetWeekday}
		if _, e3 := season.Periods(rules, start); e1 != nil || e2 != nil || e3 != nil || len(rules.Rewards) != spec.rows || len(items) != spec.items {
			return nil, fmt.Errorf("incomplete %d historical pass mail rules", spec.event)
		}
		for id, item := range items {
			if id == 0 || item.Item.ID != id || item.Item.Kind != "stackable" || !item.Item.RewardOnly ||
				item.Item.Weight != 0 || len(item.Item.Script.SHA256) != 64 || item.OriginalExpiry == "" {
				return nil, fmt.Errorf("incomplete %d historical attachment %d", spec.event, id)
			}
			if _, err := time.Parse(time.DateTime, item.OriginalExpiry); err != nil {
				return nil, fmt.Errorf("invalid %d historical attachment expiry %d", spec.event, id)
			}
		}
		for _, row := range rules.Rewards {
			if _, ok := items[row.Template]; !ok {
				return nil, fmt.Errorf("missing %d historical attachment %d", spec.event, row.Template)
			}
		}
		out = append(out, storage.LegacyPassFlow{Rules: rules, Season: season, Source: source, Items: items, ExpiryZone: time.UTC})
	}
	return out, nil
}
