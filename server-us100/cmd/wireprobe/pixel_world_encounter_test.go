package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/game/protocol"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
)

func TestPixelWorldSettlementRequiresSceneAndSurvivesReconnect(t *testing.T) {
	testPixelWorldSettlement(t, os.Getenv("US100_TEST_PIXEL_WORLD_PREVIEW"), false)
}

func TestPixelWorldObservedMaterialSettlesOnceAndSurvivesReconnect(t *testing.T) {
	testPixelWorldSettlement(t, os.Getenv("US100_TEST_PIXEL_MATERIAL_PREVIEW"), true)
}

func testPixelWorldSettlement(t *testing.T, root string, credit bool) {
	t.Helper()
	if root == "" {
		t.Skip("paired 617 world encounter preview is not supplied")
	}
	rt, err := loadWisdomPreview(filepath.Join(root, "wisdom-combined-profile.json"))
	if err != nil || rt.pixelOpen == nil || rt.pixelOpen.encounters == nil {
		t.Fatalf("invalid 617 encounter profile: %v", err)
	}
	if _, _, _, paired := rt.pixelOpen.material.Stack(); credit && !paired {
		t.Fatal("material trial did not pair the source table")
	}
	gob := rt.pixelOpen.encounters.Monsters[9]
	spawn := -1
	for i, p := range rt.pixelOpen.encounters.Spawns {
		if p.Monster == 9 {
			spawn = i
			break
		}
	}
	if spawn < 0 || gob.EXP != 51 || gob.RespawnMS != 30000 {
		t.Fatal("not the original starter monster")
	}
	loc := rt.pixelOpen.encounters.Spawns[spawn]
	f := newPassFlowFixture(t, 516)
	role, peer := f.role(t, "CombatOwner", 1, 4), f.role(t, "CombatPeer", 1, 4)
	role.WireID, peer.WireID = 71, 72
	var cat catalog.LootCatalog
	cat.Source.Checksum = rt.source
	base := worldSession{account: f.account, role: role, characters: &character.Service{Store: f.store},
		loot: &loot.Service{Store: f.store, Catalog: cat}, wisdom: rt, legacyBatchPreview: true}
	w, second, reconnect := base, base, base
	foreign := base
	foreign.role = peer
	ctx := context.Background()
	start, err := time.Parse(time.RFC3339, rt.pixelOpen.window.StartsAt)
	if err != nil {
		t.Fatal(err)
	}
	at := start.Add(time.Minute)
	body := makeEventCMD(617, 4, 9)
	refuse := func(ws *worldSession, now time.Time, cmd uint16, raw []byte) {
		t.Helper()
		rev := f.store.Database().Revision()
		p, err := ws.handleEventCommand(ctx, cmd, raw, now)
		if err != nil || len(p) != 1 || p[0].ID != cmd || !bytes.Equal(p[0].Payload, protocol.EventCommandRefused(cmd, 2, 617)) ||
			f.store.Database().Revision() != rev {
			t.Fatalf("expected non-mutating 617 refusal: %v", err)
		}
	}
	open := func(ws *worldSession, now time.Time) {
		t.Helper()
		if !ws.pixelTrialAdvertised(now) {
			t.Fatal("source-backed world trial was not admitted")
		}
		p, err := ws.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(617, 10), now)
		if err != nil || len(p) != 2 || p[0].ID != protocol.NotiPixelSnapshot {
			t.Fatalf("failed native Pixel refresh: %v", err)
		}
	}
	if !w.pixelTrialAdvertised(at) {
		t.Fatal("starter view absent")
	}
	if _, err := w.stagePixelWorldStarter(ctx, spawn, at); err == nil {
		t.Fatal("scene started before the native panel refreshed")
	}
	open(&w, at)
	open(&second, at)
	if foreign.pixelTrialAdvertised(at) {
		t.Fatal("a peer inherited the source town")
	}
	rev := f.store.Database().Revision()
	refuse(&w, at, protocol.CmdEventQuery, body)
	key, err := w.stagePixelWorldStarter(ctx, spawn, at)
	if err != nil {
		t.Fatal(err)
	}
	other, err := second.stagePixelWorldStarter(ctx, spawn, at)
	if err != nil || key == other || f.store.Database().Revision() != rev {
		t.Fatal("unsettled scenes should have separate keys without charging or adding anything")
	}
	refuse(&w, at, protocol.CmdEventQuery, body)
	if _, err := w.pixelWorldContact(other, 1, false, loc.X, loc.Y, at.Add(time.Second)); err == nil {
		t.Fatal("overlapping second scene could damage the primary scene")
	}
	if _, err := w.pixelWorldContact(key, 1, false, loc.X+91, loc.Y, at.Add(time.Second)); err == nil {
		t.Fatal("out-of-range contact damaged the source monster")
	}
	if err := w.pixelWorldFight.noteServerHit(key, 1, gob.InitialHP(), at.Add(time.Second)); err == nil {
		t.Fatal("world scene bypassed the source starter formula")
	}
	if err := w.pixelWorldMaterialObserved(key, 14, 1, at.Add(time.Second)); err == nil {
		t.Fatal("an alive monster produced a material")
	}
	knockOut := func(ws *worldSession, token [16]byte) time.Time {
		t.Helper()
		now := at.Add(time.Second)
		if hit, e := ws.pixelWorldContact(token, 1, true, loc.X, loc.Y, now); e != nil || hit.PlayerHP >= 1000 || hit.MonsterHP != gob.InitialHP() {
			t.Fatalf("original monster strike not applied: %+v %v", hit, e)
		}
		hp := gob.InitialHP()
		for n := uint32(2); n <= 10 && hp > 0; n++ {
			now = now.Add(time.Second)
			h, err := ws.pixelWorldContact(token, n, false, loc.X, loc.Y, now)
			if err != nil || h.MonsterHP >= hp {
				t.Fatalf("original club did not land: %+v %v", h, err)
			}
			hp = h.MonsterHP
		}
		if hp != 0 {
			t.Fatal("starter arithmetic did not reach a KO")
		}
		return now
	}
	done := knockOut(&w, key)
	secondDone := knockOut(&second, other)
	if f.store.Database().Revision() != rev {
		t.Fatal("damage before accepted result wrote XP, cooldown or ordinary role state")
	}
	refuse(&w, done, protocol.CmdEventQuery, makeEventCMD(617, 4, 8))
	refuse(&w, done, protocol.CmdEventAction, body)
	refuse(&foreign, done, protocol.CmdEventQuery, body)
	for _, action := range []uint32{1, 7, 13, 14, 15} {
		refuse(&w, done, protocol.CmdEventQuery, makeEventCMD(617, action, 14, 1))
	}
	who, ok := w.pixelTrialScope(done)
	if !ok {
		t.Fatal("source KO left the world context")
	}
	if _, changed, err := f.store.PreparePixelWorldEncounter(ctx, who, w.pixelTrialDay(done), rt.pixelOpen.fatigue,
		*rt.pixelOpen.encounters, spawn, hex.EncodeToString(key[:]), at, done, done,
		func(storage.PixelCandidateView, bool) error { return errors.New("test NOTI2157 serialization failure") }); err == nil || changed ||
		f.store.Database().Revision() != rev || f.store.CheckPixelWorldSpawn(ctx, who, spawn, done) != nil {
		t.Fatal("an encoding failure committed fatigue, mission progress or the persistent respawn")
	}
	if credit {
		if err := w.pixelWorldMaterialObserved(other, 14, 1, done); err == nil {
			t.Fatal("foreign scene could witness a material")
		}
		if err := w.pixelWorldMaterialObserved(key, 14, 2, done); err == nil {
			t.Fatal("unproven material quantity accepted")
		}
		if err := w.pixelWorldMaterialObserved(key, 15, 1, done); err == nil {
			t.Fatal("unproven material ID accepted")
		}
		observed := done.Add(time.Millisecond)
		if err := w.pixelWorldMaterialObserved(key, 14, 1, observed); err != nil {
			t.Fatal(err)
		}
		if err := w.pixelWorldMaterialObserved(key, 14, 1, observed); err == nil || f.store.Database().Revision() != rev {
			t.Fatal("a scene outcome was duplicated or wrote without settlement")
		}
		refuse(&w, done, protocol.CmdEventQuery, body)
		good := w.pixelWorldFight.view.base
		blocked := good.Encode()
		blocked[0x6e+4*len(good.Stacks())] = 0x34
		bad, err := protocol.DecodePixelSnapshot(blocked[:])
		if err != nil {
			t.Fatal(err)
		}
		w.pixelWorldFight.view.base = bad
		refuse(&w, observed, protocol.CmdEventQuery, body)
		w.pixelWorldFight.view.base = good
		if _, changed, err := f.store.PreparePixelWorldMaterialEncounter(ctx, who, w.pixelTrialDay(done), rt.pixelOpen.fatigue,
			*rt.pixelOpen.encounters, spawn, hex.EncodeToString(key[:]), at, done, observed, rt.pixelOpen.material,
			func(view storage.PixelCandidateView, applied bool) error {
				if !applied || view.GoblinMaterial != 1 {
					t.Fatal("projection did not see the proposed material")
				}
				return errors.New("test 617 bag encoding failure")
			}); err == nil || changed || f.store.Database().Revision() != rev ||
			f.store.CheckPixelWorldSpawn(ctx, who, spawn, observed) != nil {
			t.Fatal("failed bag projection persisted a partial 617 transaction")
		}
		state, err := f.store.ReadPixelCandidateView(ctx, who, w.pixelTrialDay(done), rt.pixelOpen.fatigue)
		if err != nil || state.GoblinMaterial != 0 || state.EncounterKills != 0 || state.Fatigue.TotalEXP != 0 {
			t.Fatalf("failed 617 bag projection was not atomic: %+v %v", state, err)
		}
	}
	checkBag := func(p []byte) {
		t.Helper()
		view, e := protocol.DecodePixelSnapshot(p)
		var mats []uint16
		for _, s := range view.Stacks() {
			if s.Item == 14 {
				mats = append(mats, s.Amount)
			}
		}
		if e != nil || (credit && (len(mats) != 1 || mats[0] != 1)) || (!credit && len(mats) != 0) {
			t.Fatalf("wrong starter material stack: %v (%v)", mats, e)
		}
	}
	report := func(at time.Time) {
		t.Helper()
		p, err := w.handleEventCommand(ctx, protocol.CmdEventQuery, body, at)
		if err != nil || len(p) != 2 || p[0].ID != protocol.NotiPixelSnapshot || p[1].ID != 681 ||
			!bytes.Equal(p[1].Payload, protocol.PixelMonsterReportACK()) {
			t.Fatalf("world report did not produce a native update and ACK: %v", err)
		}
		s, err := protocol.DecodePixelSnapshot(p[0].Payload)
		m, missionErr := s.Mission(protocol.PixelLimitedMission, 2)
		if err != nil || missionErr != nil || s.Progress() != (protocol.PixelSnapshotProgress{Level: 1, EXP: 51, Fatigue: 153}) ||
			s.Gold() != 500 || m != (protocol.PixelMissionRow{Progress: 1}) {
			t.Fatalf("invalid source KO settlement %+v/%+v: %v %v", s.Progress(), m, err, missionErr)
		}
		checkBag(p[0].Payload)
	}
	now := maxTime(done.Add(time.Millisecond), secondDone)
	report(now)
	after := f.store.Database().Revision()
	report(now)
	refuse(&second, now, protocol.CmdEventQuery, body)
	open(&reconnect, now)
	if p, err := reconnect.handleEventCommand(ctx, protocol.CmdEventQuery, makeEventCMD(617, 10), now); err != nil || len(p) != 2 {
		t.Fatalf("reconnect refresh did not project the 617 bag: %v", err)
	} else {
		checkBag(p[0].Payload)
	}
	refuse(&reconnect, now, protocol.CmdEventQuery, body)
	ready := done.Add(time.Duration(gob.RespawnMS) * time.Millisecond)
	if k, err := reconnect.stagePixelWorldStarter(ctx, spawn, ready.Add(-time.Millisecond)); err == nil || k != [16]byte{} {
		t.Fatal("same role's new connection skipped the persisted source respawn")
	}
	if k, err := reconnect.stagePixelWorldStarter(ctx, spawn, ready); err != nil || k == [16]byte{} ||
		f.store.Database().Revision() != after {
		t.Fatalf("repeat or concurrent KO recharged; respawn unavailable on boundary: %v", err)
	}
	refuse(&w, now.Add(24*time.Hour), protocol.CmdEventQuery, body)
	stored, err := f.store.LiveCharacter(role.AccountID, role.ID)
	if err != nil || !bytes.Equal(stored.State, role.State) {
		t.Fatalf("Pixel world KO changed the ordinary role: %v", err)
	}
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func TestPixelWorldEncounterProofFailsOnOtherClient(t *testing.T) {
	root := os.Getenv("US100_TEST_PIXEL_WORLD_PREVIEW")
	if root == "" {
		t.Skip("paired 617 world encounter preview is not supplied")
	}
	rt, err := loadWisdomPreview(filepath.Join(root, "wisdom-combined-profile.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := loadPixelWorldEncounter(filepath.Join(root, "pixel-encounter-proof.json"), fmt.Sprintf("%064d", 1), rt.source); err == nil {
		t.Fatal("verified 617 encounter accepted a different client fingerprint")
	}
}

func TestPixelWorldMaterialProofRejectsWrongPairAndAlteredRecord(t *testing.T) {
	root := os.Getenv("US100_TEST_PIXEL_MATERIAL_PREVIEW")
	if root == "" {
		t.Skip("paired 617 material preview is not supplied")
	}
	rt, err := loadWisdomPreview(filepath.Join(root, "wisdom-combined-profile.json"))
	if err != nil {
		t.Fatal(err)
	}
	proof := filepath.Join(root, "pixel-material-proof.json")
	raw, err := os.ReadFile(proof)
	if err != nil {
		t.Fatal(err)
	}
	var meta struct {
		Client string `json:"client_sha256"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatal(err)
	}
	unmatched := fmt.Sprintf("%064d", 1)
	if _, err := loadPixelWorldMaterial(proof, unmatched, rt.source); err == nil {
		t.Fatal("accepted a material proof for a different client")
	}
	if _, err := loadPixelWorldMaterial(proof, meta.Client, unmatched); err == nil {
		t.Fatal("accepted a material proof for a different server source")
	}
	for _, tc := range []struct{ name, old, next string }{
		{"forged_weight", `"value": 5000`, `"value": 10000`},
		{"missing_stack_limit", `"[stack limit]"`, `"[not a stack limit]"`},
		{"tampered_icon", `"Item/stackable/material.img"`, `"Item/stackable/missing.img"`},
		{"extra_json", "START_EXTRA_JSON", "{}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mutated := bytes.ReplaceAll(raw, []byte(tc.old), []byte(tc.next))
			if tc.name == "extra_json" {
				mutated = append(bytes.Clone(raw), []byte(tc.next)...)
			}
			if bytes.Equal(mutated, raw) {
				t.Fatal("test did not alter the paired evidence")
			}
			path := filepath.Join(t.TempDir(), "proof.json")
			if err := os.WriteFile(path, mutated, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := loadPixelWorldMaterial(path, meta.Client, rt.source); err == nil {
				t.Fatal("altered 617 material proof was accepted")
			}
		})
	}
}
