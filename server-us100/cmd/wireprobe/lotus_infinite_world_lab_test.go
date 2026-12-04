package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/dungeon"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
)

func TestLotusInfiniteWorldLabThroughActiveDispatcher(t *testing.T) {
	labPath := os.Getenv("US100_TEST_LOTUS_FINISH_LAB")
	if labPath == "" {
		t.Skip("requires the pinned disposable 618 executable")
	}
	lab, err := loadLotusNativeFinishLab(labPath)
	if err != nil {
		t.Fatal(err)
	}
	f := newPassFlowFixture(t, 516)
	role := f.role(t, "LotusWorld", 0, 5)
	const club = "莲花测试"
	if err = saveAdventureClub(f.store, f.account, persistedAdventureClub{Initialized: true, ClubName: club}); err != nil {
		t.Fatal(err)
	}
	lootSource, err := catalog.LoadLoot(filepath.Join("..", "..", "configs", "us100", "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	rt, err := loadLotusRuntime(os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE"), lootSource)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	start := now.Add(-time.Hour)
	season := events.SummerSeasonKey(start)
	policy := events.Neutral()
	policy.Lotus = events.SummerAttendancePolicy{Enabled: true, StartsAt: start.Format(time.RFC3339), EndsAt: now.Add(time.Hour).Format(time.RFC3339)}
	cfg := filepath.Join(t.TempDir(), "events.json")
	raw, err := json.Marshal(policy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, raw, 0600); err != nil {
		t.Fatal(err)
	}
	w := worldSession{account: f.account, role: role, eventsPath: cfg,
		characters: &character.Service{Store: f.store}, loot: &loot.Service{Store: f.store, Catalog: lootSource},
		lotus: rt, wisdom: &wisdomRuntime{combinedClient: true, source: f.flow.Source}, legacyBatchPreview: true}
	other := w // same account and role, different world connection; no cursor
	call := func(ws *worldSession, action uint32, args ...uint32) []outboundPacket {
		t.Helper()
		body := makeEventCMD(protocol.EventIDLotus, append([]uint32{action}, args...)...)
		p, e := ws.handleEventCommand(ctx, protocol.CmdEventQuery, nativeEventQueryPlain(t, body), now)
		if e != nil {
			t.Fatalf("618 action %d: %v", action, e)
		}
		return p
	}
	refused := func(p []outboundPacket) {
		t.Helper()
		if len(p) != 1 || p[0].ID != protocol.CmdEventQuery || !bytes.Equal(p[0].Payload, protocol.EventActionRefused(2, protocol.EventIDLotus)) {
			t.Fatalf("expected explicit refusal: %+v", p)
		}
	}
	status := func(pk outboundPacket, normal, infinite uint16, best uint32) {
		t.Helper()
		p := pk.Payload
		if pk.ID != protocol.NotiLotusProgress || len(p) != 40 || binary.LittleEndian.Uint16(p[2:4]) != normal ||
			binary.LittleEndian.Uint16(p[26:28]) != infinite || binary.LittleEndian.Uint32(p[32:36]) != 0 ||
			binary.LittleEndian.Uint32(p[36:]) != best {
			t.Fatalf("bad 618 lobby: %x (want %d/%d best %d)", p, normal, infinite, best)
		}
	}
	home := func(normal, infinite uint16, best uint32) {
		t.Helper()
		p := w.syncLotus(policy, now, true)
		if len(p) != 1 {
			t.Fatalf("618 lobby packets: %+v", p)
		}
		status(p[0], normal, infinite, best)
	}
	ack := func(pk outboundPacket, action, side uint32, passed bool) {
		t.Helper()
		want, e := protocol.LotusAck(protocol.LotusUIAction{Mode: 2, Op: protocol.LotusUIOp(action - 3), Selection: side}, passed)
		if e != nil || pk.ID != protocol.CmdEventQuery || !bytes.Equal(pk.Payload, want) {
			t.Fatalf("618 mode-2 ack %+v: want %x, %v", pk, want, e)
		}
	}
	rev := f.store.Database().Revision()
	refused(call(&w, 3)) // exact production/default guard
	rt.infiniteLab = lab
	refused(call(&w, 3)) // a configured lab file alone cannot authorize the socket
	w.lotusLabPeerVerified = true
	other.lotusLabPeerVerified = true
	other.legacyBatchPreview = false
	refused(call(&other, 3))
	other.legacyBatchPreview = true
	if f.store.Database().Revision() != rev {
		t.Fatal("disabled mode 2 touched storage")
	}
	home(3, 10, 0)

	// Drive the accepted settlement callback with two distinct source-shaped
	// boss completions; no wire action or repeated RunID grants an entry.
	clear := func(run string, complete bool) {
		ss := &dungeon.Session{RunID: run, Definition: catalog.DungeonDefinition{MinimumLevel: 100, BasisLevel: 100},
			Loaded: true, Room: catalog.DungeonRoom{Boss: true}, Dead: map[uint16]bool{},
			Monsters: []protocol.DungeonMonster{{Entity: 17, Rank: 3}}}
		if complete {
			ss.Dead[17] = true
			if e := ss.BossCheck(protocol.BossCheckRequest{Actor: 5, Target: 17}, 5); e != nil || !ss.Completed() {
				t.Fatalf("boss fixture did not settle: %v", e)
			}
		}
		w.activeDungeon = ss
		w.onLotusProperClear(ctx, now, 100)
		w.activeDungeon = nil
	}
	const a = "11112222333344445555666677778888"
	const b = "99992222333344445555666677778888"
	clear(a, false)
	home(3, 10, 0)
	clear(a, true)
	clear(a, true)
	home(3, 10, 0)
	clear(b, true)
	home(4, 11, 0)

	p := call(&w, 3)
	if len(p) != 2 {
		t.Fatalf("missing start handshake: %+v", p)
	}
	status(p[0], 4, 10, 0)
	ack(p[1], 3, 0, false)
	attempt := w.lotusLab.cursor.AttemptID
	st, _, _, err := f.store.MutateLotusInfinite(ctx, f.account, role.ID, rt.source, season, rt.rules.Infinite,
		storage.LotusInfiniteMutation{Action: storage.LotusRead, Day: w.activityDay(now), Now: now})
	if err != nil || st.Used != 1 || st.Proper != 2 || st.AttemptID != attempt {
		t.Fatalf("start/credit was not committed exactly once: %+v, %v", st, err)
	}
	rev = f.store.Database().Revision()
	refused(call(&w, 3))
	refused(call(&w, 0))
	refused(call(&w, 2))
	refused(call(&other, 4, uint32(st.Answers[0])))
	refused(call(&w, 4, uint32(st.Answers[0])))
	refused(call(&w, 4, 2))
	if f.store.Database().Revision() != rev {
		t.Fatal("a competing or premature request changed storage")
	}
	for i, side := range st.Answers {
		now = now.Add(time.Second)
		if p := w.syncLotus(policy, now, true); len(p) != 0 {
			t.Fatalf("home overwrote live round %d: %+v", i+1, p)
		}
		p = call(&w, 4, uint32(side))
		if len(p) != 1 {
			t.Fatalf("round %d did not send one choice Ack: %+v", i+1, p)
		}
		ack(p[0], 4, uint32(side), true)
		if (p[0].Name == "event_618_lab_perfect_correct_ack") != (i == len(st.Answers)-1) {
			t.Fatalf("wrong boundary at round %d: %s", i+1, p[0].Name)
		}
	}
	result, found, err := f.store.SettledLotusInfiniteAttempt(ctx, f.account, role.ID, rt.source, season, attempt)
	if err != nil || !found || result.Outcome != events.LotusInfinitePerfect || result.Score != 50 || !result.NewBest {
		t.Fatalf("missing owned 50/50 settlement: %+v %v %v", result, found, err)
	}
	if p := w.syncLotus(policy, now, true); len(p) != 0 {
		t.Fatalf("home overwrote the result: %+v", p)
	}
	refused(call(&w, 4, 0))
	rev = f.store.Database().Revision()
	if len(call(&w, 5)) != 0 || len(call(&w, 5)) != 0 || f.store.Database().Revision() != rev {
		t.Fatal("closing and repeating a closed result must not add an ACK or change storage")
	}
	home(4, 10, 50)
	rank := lotusRankHandler("127.0.0.1:38963", f.store, rt.source, cfg, func() time.Time { return now })
	for _, path := range []string{lotusRankTop, lotusRankSearch + "?adventureName=" + url.QueryEscape(club)} {
		req := httptest.NewRequest("GET", "http://127.0.0.1:38963"+path, nil)
		req.RemoteAddr = "127.0.0.1:29049"
		rec := httptest.NewRecorder()
		rank.ServeHTTP(rec, req)
		if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `[{"rank":1,"adventureName":"莲花测试","stage":50}]` {
			t.Fatalf("618 world→rank %s: %d %s", path, rec.Code, rec.Body)
		}
	}

	// Pending popup on teardown is closed without being a scored result.
	if p := call(&w, 3); len(p) != 2 {
		t.Fatalf("reopen handshake: %+v", p)
	}
	newAttempt := w.lotusLab.cursor.AttemptID
	if e := w.stopLotusWorldLab(ctx, now.Add(time.Millisecond)); e != nil {
		t.Fatal(e)
	}
	if _, found, e := f.store.SettledLotusInfiniteAttempt(ctx, f.account, role.ID, rt.source, season, newAttempt); e != nil || found {
		t.Fatalf("abandoned attempt was scored: %v %v", found, e)
	}
	refused(call(&other, 4, 0))
	home(4, 9, 50)
}
