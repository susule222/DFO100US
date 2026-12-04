package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/catalog/pvf"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

func loadPixelKillMission(t *testing.T) catalog.PixelKillMission {
	t.Helper()
	root := os.Getenv("US100_TEST_PIXEL_TOWN_SOURCE")
	if root == "" {
		t.Skip("pinned Pixel event mission source required")
	}
	const sha = "7b1d3bf838270fe617791c8ba01f8b7936a4aaa631ee4a7a5cc956365326fdd6"
	p := filepath.Join(root, "source", "07-legendofbitsevent.evt")
	b, err := os.ReadFile(p + ".bin")
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(b)) != sha {
		t.Fatalf("incorrect stock Pixel mission source: %v", err)
	}
	rec := catalog.ScriptRecord{Path: "live/event/kor/2021/1021_legendofbits/evt/legendofbitsevent.evt", SHA256: sha}
	raw, err := os.ReadFile(p + ".tokens.json")
	if err != nil || json.Unmarshal(raw, &rec.Cells) != nil {
		t.Fatalf("incorrect stock Pixel mission tokens: %v", err)
	}
	m, err := catalog.ParsePixelKillMission(rec)
	if err != nil {
		t.Fatal(err)
	}
	for i := range rec.Cells {
		if rec.Cells[i].Value == 1500 && i > 1 && rec.Cells[i-2].Text == "kill monster" {
			rec.Cells[i].Value = 1501
		}
	}
	if _, err := catalog.ParsePixelKillMission(rec); err == nil {
		t.Fatal("modified stock objective qualified for the native mission slot")
	}
	return m
}

func TestPixelNativeMonsterReportRequiresAuthorizedSceneKO(t *testing.T) {
	bundle := os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE")
	encounters := os.Getenv("US100_TEST_PIXEL_ENCOUNTER_SOURCE")
	if bundle == "" || encounters == "" {
		t.Skip("pinned Pixel encounter and activity evidence required")
	}
	read := func(path string, out any) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, out); err != nil {
			t.Fatal(err)
		}
	}
	var src struct {
		Source pvf.ArchiveSnapshot
		Pixel  catalog.LegacyPixelRules `json:"pixel_warrior"`
	}
	var source struct {
		Index, Layout catalog.ScriptRecord
		Scripts       map[string]catalog.ScriptRecord
	}
	read(filepath.Join(bundle, "source-rules.json"), &src)
	read(encounters, &source)
	roster, err := catalog.ParsePixelEncounterCatalog(source.Index, source.Layout, source.Scripts)
	if err != nil {
		t.Fatal(err)
	}
	gob := roster.Monsters[9]
	if gob.InitialHP() != 1040 || gob.EXP != 51 || gob.RespawnMS != 30000 || gob.AttackMS != 1000 {
		t.Fatalf("wrong native Goblin source: %+v", gob)
	}
	spawn := -1
	for i, s := range roster.Spawns {
		if s.Monster == gob.ID {
			spawn = i
			break
		}
	}
	if spawn < 0 {
		t.Fatal("did not locate a Goblin in the stock map")
	}
	f := newPassFlowFixture(t, 516)
	role := f.role(t, "PixelFight", 1, 4)
	other := f.role(t, "PixelPeer", 1, 4)
	who := storage.PixelFatigueOwner{Account: role.AccountID, Role: role.ID, Source: role.ConfigVersion, Season: "1796169600"}
	if src.Source.Checksum != who.Source {
		t.Fatal("activity and character source mismatch")
	}
	peer := who
	peer.Role = other.ID
	ctx := context.Background()
	now := time.Date(2026, time.December, 3, 10, 0, 0, 0, time.UTC)
	day := now.Format(time.DateOnly)
	med := loadPixelMedicineFixture(t)
	mission := loadPixelKillMission(t)
	if err := f.store.SeedPixelBattleMedicine(ctx, who, med, 0, 800, 800, 2, now); err != nil {
		t.Fatal(err)
	}
	base := make([]byte, protocol.PixelSnapshotSize)
	base[0] = 1
	binary.LittleEndian.PutUint32(base[4:], src.Pixel.DefaultGold)
	binary.LittleEndian.PutUint16(base[0x4e:], 1)
	binary.LittleEndian.PutUint16(base[0x6c:], 2)
	binary.LittleEndian.PutUint16(base[0x6e:], uint16(src.Pixel.StarterStack[0]))
	binary.LittleEndian.PutUint16(base[0x70:], uint16(src.Pixel.StarterStack[1]))
	binary.LittleEndian.PutUint16(base[0x72:], med.LocalItem)
	binary.LittleEndian.PutUint16(base[0x74:], 2)
	base[0x708] = 0xa4 // unresolved base state is not silently replaced
	view, err := newPixelActivityReplay(who, src.Pixel, med, base)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := view.withKillMission(catalog.PixelKillMission{}); err == nil {
		t.Fatal("unverified kill objective enabled the mission lane")
	}
	view, err = view.withKillMission(mission)
	if err != nil {
		t.Fatal(err)
	}
	scene, err := newPixelEncounterReplay(f.store, view, roster)
	if err != nil {
		t.Fatal(err)
	}
	rev := f.store.Database().Revision()
	if p, err := scene.view.prime(ctx, f.store, who, day, now); err != nil || len(p.Payload) != 3164 {
		t.Fatalf("isolated opening without confirmed authored state: %v", err)
	}
	raw := []byte{0x69, 0x02, 0, 0, 4, 0, 0, 0, 9, 0, 0, 0}
	testReject := func(id storage.PixelFatigueOwner, date string, at time.Time, cmd uint16, p []byte) {
		t.Helper()
		before := f.store.Database().Revision()
		if out, made, err := scene.report(ctx, id, date, at, cmd, p); err == nil || made || len(out) != 0 ||
			f.store.Database().Revision() != before {
			t.Fatalf("untrusted native report mutated state: %v", err)
		}
	}
	testReject(who, day, now, 681, raw)
	token, err := scene.stage(ctx, who, day, spawn, now)
	if err != nil || token == [16]byte{} || f.store.Database().Revision() != rev {
		t.Fatalf("staging live source scene altered persistence: %v", err)
	}
	testReject(who, day, now, 681, raw)
	if err := scene.noteServerHit(token, 1, 1039, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := scene.noteServerHit(token, 1, 1039, now.Add(time.Second)); err == nil {
		t.Fatal("one damage receipt applied twice")
	}
	testReject(who, day, now.Add(time.Second), 681, raw)
	rezero := now.Add(2 * time.Second)
	if err := scene.noteServerHit(token, 2, 1, rezero); err != nil {
		t.Fatal(err)
	}
	bad := bytes.Clone(raw)
	bad[8] = 8
	testReject(who, day, rezero, 681, bad)
	testReject(peer, day, rezero, 681, raw)
	testReject(who, day, rezero, 680, raw)
	testReject(who, "2026-12-04", rezero, 681, raw)
	testReject(who, day, now, 681, raw)
	testReject(who, day, rezero, 681, []byte{0x69, 2, 0, 0, 3, 0, 0, 0})
	testReject(who, day, rezero, 681, append(bytes.Clone(raw), 0, 0, 0, 1))
	if _, changed, err := f.store.PreparePixelEncounter(ctx, who, day, src.Pixel, roster, spawn, hex.EncodeToString(token[:]),
		func(storage.PixelCandidateView, bool) error { return errors.New("unencodable candidate status") }); err == nil || changed ||
		f.store.Database().Revision() != rev {
		t.Fatal("NOTI2157 preparation failure did not revert the entire KO transaction")
	}
	if st, err := f.store.ReadPixelCandidateView(ctx, who, day, src.Pixel); err != nil || st.EncounterKills != 0 {
		t.Fatalf("failed candidate KO leaked mission progress: %+v %v", st, err)
	}
	var wg sync.WaitGroup
	credited := make(chan bool, 6)
	for range 6 {
		wg.Go(func() {
			p, made, err := scene.report(ctx, who, day, rezero, 681, append(bytes.Clone(raw), 0, 0, 0, 0))
			credited <- made
			if err != nil || len(p) != 2 || p[0].ID != 2157 || p[0].Kind != 0 || p[1].ID != 681 || p[1].Kind != 1 ||
				!bytes.Equal(p[1].Payload, protocol.PixelMonsterReportACK()) {
				t.Errorf("wrong native KO plan: %v", err)
				return
			}
			s, err := protocol.DecodePixelSnapshot(p[0].Payload)
			row, rowErr := s.Mission(protocol.PixelLimitedMission, 2)
			if err != nil || rowErr != nil || s.Progress() != (protocol.PixelSnapshotProgress{Level: 1, EXP: 51, Fatigue: 153}) ||
				row != (protocol.PixelMissionRow{Progress: 1}) || p[0].Payload[0x708] != 0xa4 ||
				binary.LittleEndian.Uint16(p[0].Payload[0x74:]) != 2 {
				t.Errorf("wrong projected scene reward: %+v, mission %+v, %v / %v", s.Progress(), row, err, rowErr)
			}
		})
	}
	wg.Wait()
	close(credited)
	count := 0
	for applied := range credited {
		if applied {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected exactly one commit across duplicate reports, got %d", count)
	}
	tomorrow := now.AddDate(0, 0, 1)
	reopened, err := view.prime(ctx, f.store, who, tomorrow.Format(time.DateOnly), tomorrow)
	if err != nil {
		t.Fatal(err)
	}
	s, err := protocol.DecodePixelSnapshot(reopened.Payload)
	row, rowErr := s.Mission(protocol.PixelLimitedMission, 2)
	if err != nil || rowErr != nil || row != (protocol.PixelMissionRow{Progress: 1}) || s.Progress().Fatigue != 156 {
		t.Fatalf("day changed limited mission instead of fatigue: %+v %+v %v / %v", row, s.Progress(), err, rowErr)
	}
	if st, err := f.store.ReadPixelCandidateView(ctx, peer, day, src.Pixel); err != nil || st.EncounterKills != 0 {
		t.Fatalf("first role's kill was credited to its peer: %+v %v", st, err)
	}
	before := f.store.Database().Revision()
	if _, err := scene.stage(ctx, who, day, spawn, rezero.Add(30*time.Second-time.Millisecond)); err == nil {
		t.Fatal("source respawn timer was skipped")
	}
	if _, err := scene.stage(ctx, who, day, spawn, rezero.Add(30*time.Second)); err != nil {
		t.Fatalf("source respawn was not available: %v", err)
	}
	if err := scene.noteServerHit(token, 3, 1040, rezero.Add(time.Minute)); err == nil {
		t.Fatal("stale token damaged the new scene")
	}
	testReject(who, day, rezero.Add(time.Minute), 681, raw)
	ordinary, err := f.store.LiveCharacter(who.Account, who.Role)
	if err != nil || !bytes.Equal(ordinary.State, role.State) || f.store.Database().Revision() != before {
		t.Fatal("Pixel combat path altered the ordinary character or mutated an invalid report")
	}
	if _, applied, err := f.store.SettlePixelKillFatigue(ctx, who, day, src.Pixel, "11111111111111111111111111111111"); err != nil || !applied {
		t.Fatalf("could not exercise budget-only kill receipt: %v", err)
	}
	if st, err := f.store.ReadPixelCandidateView(ctx, who, day, src.Pixel); err != nil || st.EncounterKills != 1 || st.Fatigue.Left != 150 {
		t.Fatalf("budget-only settlement advanced the mission: %+v %v", st, err)
	}
}
