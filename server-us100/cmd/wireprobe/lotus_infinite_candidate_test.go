package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

func TestLotusInfiniteHomeUsesSettledBestAfterPerfectRun(t *testing.T) {
	s, _, ch := setupBoosterTestStore(t, nil)
	ctx := context.Background()
	start := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	const season, owner, day, tomorrow = "1796169600", "00112233445566778899aabbccddeeff", "2026-12-02", "2026-12-03"
	mode := catalog.LegacyLotusMode{Daily: 10, Proper: 2, Max: 50, Characters: 2, Questions: 50, NPCMax: 100, MoveMS: 807, ChoiceMS: 10010}
	base, err := protocol.LotusProgress(2, 1, [6]byte{1}, [6][2]bool{{false, true}})
	if err != nil {
		t.Fatal(err)
	}
	// Sentinel at the current-round word: it must not be overwritten with
	// a fabricated next round after the last correct choice.
	base[0x20], base[0x21], base[0x22], base[0x23] = 0xba, 0xce, 0x77, 0x99
	project := func(date string, at time.Time, chances uint16, best uint32) {
		t.Helper()
		n, err := projectLotusInfiniteHome(ctx, s, ch.AccountID, ch.ID, ch.ConfigVersion, season, date, at, mode, base)
		if err != nil || n.Kind != 0 || n.ID != protocol.NotiLotusProgress || len(n.Payload) != 40 {
			t.Fatalf("invalid NOTI2160: %+v %v", n, err)
		}
		if binary.LittleEndian.Uint16(n.Payload[26:28]) != chances || binary.LittleEndian.Uint32(n.Payload[36:40]) != best ||
			!bytes.Equal(n.Payload[:26], base[:26]) || !bytes.Equal(n.Payload[28:36], base[28:36]) {
			t.Fatalf("didn't preserve normal history or opaque fields: %x", n.Payload)
		}
	}
	mutate := func(action storage.LotusNormalAction, at time.Time) (events.LotusInfiniteState, bool, bool) {
		t.Helper()
		st, correct, ended, err := s.MutateLotusInfinite(ctx, ch.AccountID, ch.ID, ch.ConfigVersion, season, mode,
			storage.LotusInfiniteMutation{Action: action, Now: at, Day: day, Owner: owner})
		if err != nil {
			t.Fatal(err)
		}
		return st, correct, ended
	}
	project(day, start, 10, 0)
	mutate(storage.LotusBegin, start)
	for i := 1; i <= events.LotusInfiniteQuestions; i++ {
		st, correct, ended := mutate(storage.LotusChoose, start.Add(time.Duration(i)*time.Second))
		if i == 50 {
			if !correct || !ended || st.Best.Score != 50 || st.Active.Actor != 0 {
				t.Fatalf("perfect candidate result didn't settle: %+v", st.Best)
			}
		} else if !correct || ended || st.Best.Score != 0 {
			t.Fatalf("wrong live interim state at round %d: %+v", i, st.Best)
		}
	}
	project(day, start.Add(time.Minute), 9, 50)
	project(tomorrow, start.Add(24*time.Hour), 10, 50)
	other := base
	other[36] = 50
	if _, err := projectLotusInfiniteHome(ctx, s, ch.AccountID, ch.ID, ch.ConfigVersion, season, day, start, mode, other); err == nil {
		t.Fatal("quietly overwrote a previously projected personal best")
	}
}

func TestLotusInfiniteReplaySeparatesNativeChoiceFromTerminalResult(t *testing.T) {
	dir := os.Getenv("US100_TEST_LOTUS_INFINITE_SOURCE")
	if dir == "" {
		t.Skip("original Lotus event export not supplied")
	}
	evt := catalog.ScriptRecord{Path: "live/event/kor/2021/1111_lotusgame/luckygameevent.evt",
		SHA256: "08dda44d374e9bce328e38ac7021f92bc086e9619b2f207dc1c4af76c1794d1d"}
	raw, err := os.ReadFile(filepath.Join(dir, "00-luckygameevent.evt.bin"))
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != evt.SHA256 {
		t.Fatalf("wrong original Lotus EVT: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "00-luckygameevent.evt.tokens.json"))
	if err != nil || json.Unmarshal(data, &evt.Cells) != nil {
		t.Fatalf("wrong typed Lotus EVT: %v", err)
	}
	rules, err := catalog.ParseLegacyLotus(evt)
	if err != nil || !events.ValidLotusInfiniteMode(rules.Infinite) {
		t.Fatalf("could not recover the original mode 2: %v", err)
	}
	store, _, ch := setupBoosterTestStore(t, nil)
	ctx := context.Background()
	start := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	const day, season, owner = "2026-12-02", "1796169600", "00112233445566778899aabbccddeeff"
	base, err := protocol.LotusProgress(2, 1, [6]byte{1}, [6][2]bool{{false, true}})
	if err != nil {
		t.Fatal(err)
	}
	base[32], base[35] = 0xfe, 0x9a // unrelated live-round cache: do not rewrite
	v := lotusInfiniteReplay{account: ch.AccountID, role: ch.ID, source: ch.ConfigVersion,
		season: season, owner: owner, mode: rules.Infinite, normal: base}
	request := func(action uint32, args ...uint32) []byte {
		p := binary.LittleEndian.AppendUint32(nil, 618)
		p = binary.LittleEndian.AppendUint32(p, action)
		for _, a := range args {
			p = binary.LittleEndian.AppendUint32(p, a)
		}
		return p
	}
	checkACK := func(p outboundPacket, wantAction, side, correct uint32) {
		t.Helper()
		if p.Kind != 1 || p.ID != 681 || len(p.Payload) != 45 || p.Payload[0] != 1 ||
			binary.LittleEndian.Uint32(p.Payload[1:]) != 618 ||
			binary.LittleEndian.Uint32(p.Payload[5:]) != wantAction ||
			binary.LittleEndian.Uint32(p.Payload[9:]) != side ||
			binary.LittleEndian.Uint32(p.Payload[13:]) != correct {
			t.Fatalf("unrecognized native Lotus acknowledgement: %+v", p)
		}
		for _, b := range p.Payload[17:] {
			if b != 0 {
				t.Fatal("ACK leaked unplayed answers or fabricated a terminal flag")
			}
		}
	}
	checkStatus := func(p outboundPacket, left uint16, best uint32) {
		t.Helper()
		if p.Kind != 0 || p.ID != 2160 || len(p.Payload) != 40 ||
			binary.LittleEndian.Uint16(p.Payload[26:]) != left || binary.LittleEndian.Uint32(p.Payload[36:]) != best ||
			!bytes.Equal(base[:26], p.Payload[:26]) || !bytes.Equal(base[28:36], p.Payload[28:36]) {
			t.Fatalf("mode-2 home stomped normal history or native round cache: %+v", p)
		}
	}
	act := func(v lotusInfiniteReplay, cursor *storage.LotusInfiniteCursor, at time.Time, p []byte) (lotusInfiniteReplayReply, error) {
		return v.act(ctx, store, day, at, 681, p, cursor, [events.LotusInfiniteQuestions]byte{})
	}
	reject := func(v lotusInfiniteReplay, cursor *storage.LotusInfiniteCursor, at time.Time, p []byte) {
		t.Helper()
		rev := store.Database().Revision()
		r, err := act(v, cursor, at, p)
		if err == nil || r.next != nil || len(r.packets) != 0 || r.settled.AttemptID != 0 || store.Database().Revision() != rev {
			t.Fatalf("invalid or stale choice consumed state: %+v %v", r, err)
		}
	}
	closeNoop := func(v lotusInfiniteReplay, cursor *storage.LotusInfiniteCursor, at time.Time) {
		t.Helper()
		rev := store.Database().Revision()
		r, err := act(v, cursor, at, request(5))
		if err != nil || r.next != nil || len(r.packets) != 0 || r.settled.AttemptID != 0 || store.Database().Revision() != rev {
			t.Fatalf("repeat of the settled close was not silent and idempotent: %+v %v", r, err)
		}
	}
	begin := func(at time.Time, left uint16, best uint32) *storage.LotusInfiniteCursor {
		t.Helper()
		r, err := act(v, nil, at, request(3))
		if err != nil || r.next == nil || r.next.Answered != 0 || len(r.packets) != 2 {
			t.Fatalf("candidate start did not follow native status/ack sequence: %+v %v", r, err)
		}
		checkStatus(r.packets[0], left, best)
		checkACK(r.packets[1], 3, 0, 0)
		return r.next
	}
	broken := v
	broken.normal[26] = 1
	reject(broken, nil, start, request(3)) // encode failure cannot charge a chance
	reject(v, nil, start, request(0))      // normal mode is not routed here
	cursor := begin(start, 9, 0)
	first := *cursor
	reject(v, cursor, start.Add(time.Millisecond), request(4, 0))
	foreign := v
	foreign.owner = "99887766554433221100ffeeddccbbaa"
	reject(foreign, cursor, start.Add(time.Second), request(4, 0))
	for i := uint8(1); i <= events.LotusInfiniteQuestions; i++ {
		at := start.Add(time.Duration(i) * time.Second)
		r, err := act(v, cursor, at, request(4, 0))
		if err != nil {
			t.Fatalf("round %d failed: %v", i, err)
		}
		if i < events.LotusInfiniteQuestions {
			if r.next == nil || r.next.Answered != i || r.next.AttemptID != first.AttemptID || len(r.packets) != 1 ||
				r.settled.AttemptID != 0 {
				t.Fatalf("round %d emitted the wrong transition: %+v", i, r)
			}
			checkACK(r.packets[0], 4, 0, 1)
			if i == 1 {
				reject(v, &first, at.Add(time.Second), request(4, 0))
			}
			cursor = r.next
			continue
		}
		if r.next != nil || len(r.packets) != 0 || r.settled.Score != 50 || r.settled.Outcome != events.LotusInfinitePerfect || !r.settled.NewBest {
			t.Fatalf("score 50 was turned into a next-round or false wrong ACK: %+v", r)
		}
		reject(v, cursor, at, request(4, 0))
		closeNoop(v, cursor, at)
		home, result, err := v.settledHome(ctx, store, first.AttemptID, day, at)
		if err != nil || r.settled != result {
			t.Fatalf("could not read the settled owner on explicit home reopen: %+v %v", result, err)
		}
		checkStatus(home, 9, 50)
	}
	later := start.Add(time.Minute)
	lastPerfectCursor := *cursor
	cursor = begin(later, 8, 50)
	reject(v, &lastPerfectCursor, later, request(5))
	reject(v, &first, later.Add(time.Second), request(4, 0))
	r, err := act(v, cursor, later.Add(time.Second), request(4, 1))
	if err != nil || r.next != nil || len(r.packets) != 1 || r.settled.Outcome != events.LotusInfiniteWrong || r.settled.Score != 0 {
		t.Fatalf("wrong choice lost its distinct native callback: %+v %v", r, err)
	}
	checkACK(r.packets[0], 4, 1, 0)
	later = later.Add(time.Minute)
	cursor = begin(later, 7, 50)
	cutoff := later.Add(time.Duration(rules.Infinite.MoveMS+rules.Infinite.ChoiceMS)*time.Millisecond + 10*time.Second) // current candidate grace
	r, err = act(v, cursor, cutoff.Add(time.Millisecond), request(4, 0))
	if err != nil || r.next != nil || len(r.packets) != 0 || r.settled.Outcome != events.LotusInfiniteTimeout ||
		r.settled.FinishedMS != cutoff.UnixMilli() {
		t.Fatalf("late input fabricated a wrong choice ACK or changed cutoff: %+v %v", r, err)
	}
	closeNoop(v, cursor, cutoff.Add(time.Millisecond))

	t.Run("action_5_abandon_then_action_3_retry", func(t *testing.T) {
		at := start.Add(3 * time.Minute)
		c := begin(at, 6, 50)
		next, err := act(v, c, at.Add(time.Second), request(4, 0))
		if err != nil || next.next == nil || next.next.Answered != 1 {
			t.Fatalf("advance before leave: %+v %v", next, err)
		}
		closeAt := at.Add(2 * time.Second)
		reject(v, c, closeAt, request(5)) // old round of the same attempt
		reject(foreign, next.next, closeAt, request(5))
		reject(v, nil, closeAt, request(5))
		reject(v, next.next, closeAt, request(5, 0)) // native body has no extra word
		reject(v, next.next, closeAt, request(2))    // normal leave doesn't affect mode 2
		reject(v, nil, closeAt, request(3))          // still active; can't bypass the leave
		left, err := act(v, next.next, closeAt, request(5))
		if err != nil || left.next != nil || left.settled.AttemptID != 0 || len(left.packets) != 0 {
			t.Fatalf("leave manufactured an outcome or client transition: %+v %v", left, err)
		}
		if _, found, err := store.SettledLotusInfiniteAttempt(ctx, v.account, v.role, v.source, v.season, c.AttemptID); err != nil || found {
			t.Fatalf("early leave populated the score ledger: %t %v", found, err)
		}
		closeNoop(v, next.next, closeAt)
		reject(foreign, next.next, closeAt, request(5))
		retry := begin(closeAt, 5, 50)
		if retry.AttemptID != c.AttemptID+1 {
			t.Fatal("native retry did not create a fresh attempt")
		}
		reject(v, next.next, closeAt, request(5))
		cursor, later = retry, closeAt
	})
	t.Run("action_5_at_cutoff_settles_timeout_once", func(t *testing.T) {
		at := later.Add(time.Second)
		next, err := act(v, cursor, at, request(4, 0))
		if err != nil || next.next == nil || next.next.Answered != 1 {
			t.Fatalf("advance before cutoff: %+v %v", next, err)
		}
		deadline := at.Add(time.Duration(rules.Infinite.MoveMS+rules.Infinite.ChoiceMS)*time.Millisecond + 10*time.Second)
		reject(foreign, next.next, deadline, request(5))
		reply, err := act(v, next.next, deadline, request(5))
		if err != nil || reply.next != nil || len(reply.packets) != 0 ||
			reply.settled.Outcome != events.LotusInfiniteTimeout || reply.settled.Score != 1 ||
			reply.settled.FinishedMS != deadline.UnixMilli() || reply.settled.NewBest {
			t.Fatalf("close at cutoff did not produce silent, correct timeout: %+v %v", reply, err)
		}
		closeNoop(v, next.next, deadline)
		home, result, err := v.settledHome(ctx, store, next.next.AttemptID, day, deadline)
		if err != nil || result != reply.settled {
			t.Fatalf("persisted timeout could not be read: %+v %v", result, err)
		}
		checkStatus(home, 5, 50)
	})
}

func TestLotusFinishLabOnlyEmitsFinalCorrectForPinnedClient(t *testing.T) {
	path := os.Getenv("US100_TEST_LOTUS_FINISH_LAB")
	if path == "" {
		t.Skip("pinned Lotus laboratory client not supplied")
	}
	lab, err := loadLotusNativeFinishLab(path)
	if err != nil {
		t.Fatal(err)
	}
	wrong := filepath.Join(t.TempDir(), "wrong-build.exe")
	if err := os.WriteFile(wrong, []byte("not the verified laboratory client"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadLotusNativeFinishLab(wrong); err == nil {
		t.Fatal("unrelated client passed terminal pairing")
	}
	db, _, ch := setupBoosterTestStore(t, nil)
	ctx := context.Background()
	start := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	day := start.Format(time.DateOnly)
	v := lotusInfiniteReplay{account: ch.AccountID, role: ch.ID, source: ch.ConfigVersion,
		season: "1796342400", owner: "00112233445566778899aabbccddeeff",
		mode: catalog.LegacyLotusMode{Daily: 10, Proper: 2, Max: 50, Characters: 2, Questions: 50, NPCMax: 100, MoveMS: 807, ChoiceMS: 10010}}
	bad := v
	bad.normal[0x20] = 1
	if _, err := bad.withNativeFinishLab(lab); err == nil {
		t.Fatal("partially played base could offset the native finish threshold")
	}
	v, err = v.withNativeFinishLab(lab)
	if err != nil {
		t.Fatal(err)
	}
	var seed [events.LotusInfiniteQuestions]byte
	seed[49] = 1 // check that final ACK also reports the actual side
	r, err := v.act(ctx, db, day, start, 681, makeEventCMD(618, 3), nil, seed)
	if err != nil || r.next == nil || len(r.packets) != 2 {
		t.Fatalf("no mode 2 start for a pinned client: %v", err)
	}
	for i := range seed {
		old := r.next
		now := start.Add(time.Second * time.Duration(i+1))
		r, err = v.act(ctx, db, day, now, 681, makeEventCMD(618, 4, uint32(seed[i])), old, seed)
		if err != nil || len(r.packets) != 1 || r.packets[0].ID != 681 ||
			!bytes.Equal(r.packets[0].Payload, protocol.EventActionSuccess(618, [10]uint32{4, uint32(seed[i]), 1})) {
			t.Fatalf("wrong corrected choice vector in round %d: %v", i+1, err)
		}
		if i < len(seed)-1 {
			if r.next == nil || r.next.Answered != uint8(i+1) || r.settled.AttemptID != 0 {
				t.Fatalf("resolved before source terminal round: %+v", r)
			}
		} else {
			if r.next != nil || r.settled.Score != 50 || r.settled.Outcome != events.LotusInfinitePerfect {
				t.Fatalf("missing terminal storage result: %+v", r)
			}
			rev := db.Database().Revision()
			if again, err := v.act(ctx, db, day, now, 681, makeEventCMD(618, 4, 1), old, seed); err == nil ||
				len(again.packets) != 0 || db.Database().Revision() != rev {
				t.Fatal("terminal correct callback could play twice")
			}
			home, got, err := v.settledHome(ctx, db, old.AttemptID, day, now)
			if err != nil || got != r.settled || binary.LittleEndian.Uint32(home.Payload[36:]) != 50 {
				t.Fatalf("paired finish did not preserve the readback best: %v", err)
			}
		}
	}
}
