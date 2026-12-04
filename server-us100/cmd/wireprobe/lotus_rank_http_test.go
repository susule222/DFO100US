package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/events"
	"dfolan/internal/storage"
)

func TestLotusRankHTTPUsesOwnedSeasonRows(t *testing.T) {
	s, _, role := setupBoosterTestStore(t, nil)
	const club = "海鸥工坊"
	if err := saveAdventureClub(s, role.AccountID, persistedAdventureClub{Initialized: true, ClubName: club}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	start := now.Add(-time.Hour)
	season := events.SummerSeasonKey(start)
	mode := catalog.LegacyLotusMode{Daily: 10, Proper: 2, Max: 50, Characters: 2, Questions: 50, NPCMax: 100, MoveMS: 807, ChoiceMS: 10010}
	const owner = "00112233445566778899aabbccddeeff"
	for i, op := range []storage.LotusNormalAction{storage.LotusBegin, storage.LotusChoose, storage.LotusChoose, storage.LotusChoose} {
		side := uint32(0)
		if i == 3 {
			side = 1
		}
		if _, _, _, err := s.MutateLotusInfinite(context.Background(), role.AccountID, role.ID, role.ConfigVersion, season, mode,
			storage.LotusInfiniteMutation{Action: op, Owner: owner, Day: now.Format(time.DateOnly), Now: now.Add(time.Duration(i) * time.Second), Side: side}); err != nil {
			t.Fatal(err)
		}
	}
	policy := events.Neutral()
	policy.Lotus = events.SummerAttendancePolicy{Enabled: true, StartsAt: start.Format(time.RFC3339), EndsAt: now.Add(time.Hour).Format(time.RFC3339)}
	dir := t.TempDir()
	config := filepath.Join(dir, "events.json")
	raw, _ := json.Marshal(policy)
	if err := os.WriteFile(config, raw, 0600); err != nil {
		t.Fatal(err)
	}
	const host = "127.0.0.1:38963"
	handler := lotusRankHandler(host, s, role.ConfigVersion, config, func() time.Time { return now })
	get := func(overrides func(*httptest.ResponseRecorder), method, hostname, path, remote string, code int) string {
		t.Helper()
		r := httptest.NewRequest(method, "http://"+hostname+path, nil)
		r.RemoteAddr = remote
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		if rec.Code != code {
			t.Fatalf("%s got %d want %d: %s", path, rec.Code, code, rec.Body)
		}
		if overrides != nil {
			overrides(rec)
		}
		return rec.Body.String()
	}
	for _, path := range []string{lotusRankTop, lotusRankSearch + "?adventureName=" + url.QueryEscape(club)} {
		body := get(nil, "GET", host, path, "127.0.0.1:29049", 200)
		if strings.TrimSpace(body) != `[{"rank":1,"adventureName":"海鸥工坊","stage":2}]` {
			t.Fatalf("changed native field names, provenance or representation: %q", body)
		}
	}
	if body := get(nil, "GET", host, lotusRankSearch+"?adventureName=none", "127.0.0.1:29049", 200); strings.TrimSpace(body) != "[]" {
		t.Fatalf("empty search response is not a native array: %q", body)
	}
	get(nil, "GET", host, lotusRankSearch+"?adventureName=x&adventureName=y", "127.0.0.1:29049", 400)
	get(nil, "GET", host, lotusRankTop, "192.0.2.1:29049", 404)
	get(nil, "GET", "invalid.local", lotusRankTop, "127.0.0.1:29049", 404)
	get(nil, "POST", host, lotusRankTop, "127.0.0.1:29049", 405)
	now = now.Add(3 * time.Hour)
	get(nil, "GET", host, lotusRankTop, "127.0.0.1:29049", 404)
}

func TestLotusRankReceiptRequiresExactCandidateBind(t *testing.T) {
	path := os.Getenv("US100_TEST_LOTUS_RANK_RECEIPT")
	if path == "" {
		t.Skip("requires the client candidate with Lotus rank loopback")
	}
	if e := loadLotusRankReceipt(path, "127.0.0.1:38963"); e != nil {
		t.Fatal(e)
	}
	for _, bind := range []string{"127.0.0.1:38964", "0.0.0.0:38963", "192.0.2.1:38963", "127.0.0.1:0"} {
		if e := loadLotusRankReceipt(path, bind); e == nil {
			t.Fatalf("allowed unpaired or nonloopback bind %q", bind)
		}
	}
}
