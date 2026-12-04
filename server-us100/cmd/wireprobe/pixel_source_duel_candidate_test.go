package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

func TestPixelSourceDuelColdStartsAndComputesBothSides(t *testing.T) {
	rulesDir := os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE")
	encounterPath := os.Getenv("US100_TEST_PIXEL_ENCOUNTER_SOURCE")
	gearRoot := os.Getenv("US100_TEST_PIXEL_STARTER_SOURCE")
	if rulesDir == "" || encounterPath == "" || gearRoot == "" {
		t.Skip("original activity, encounter and starter source required")
	}
	read := func(path string, out any) {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatal(err)
		}
	}
	var cfg struct {
		Pixel catalog.LegacyPixelRules `json:"pixel_warrior"`
	}
	var src struct {
		Index, Layout catalog.ScriptRecord
		Scripts       map[string]catalog.ScriptRecord
	}
	read(filepath.Join(rulesDir, "source-rules.json"), &cfg)
	read(encounterPath, &src)
	roster, err := catalog.ParsePixelEncounterCatalog(src.Index, src.Layout, src.Scripts)
	if err != nil {
		t.Fatal(err)
	}
	town, townSrc := loadPixelTownFixture(t)
	const clubSHA = "0f0b7c53734809720fb349469213510b11a68ef96f69c615109896a29e6e8723"
	club := catalog.ScriptRecord{Path: "live/event/kor/2021/1021_legendofbits/evt/item/equipment/weapon_01.evt", SHA256: clubSHA}
	b, err := os.ReadFile(filepath.Join(gearRoot, "00-weapon_01.evt.bin"))
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(b)) != clubSHA {
		t.Fatalf("wrong club source: %v", err)
	}
	read(filepath.Join(gearRoot, "00-weapon_01.evt.tokens.json"), &club.Cells)
	combat, err := catalog.ParsePixelStarterCombat(townSrc.Environment, townSrc.Avatar, club)
	if err != nil {
		t.Fatal(err)
	}
	var spawn int = -1
	for i, s := range roster.Spawns {
		if s.Monster == 9 {
			spawn = i
			break
		}
	}
	if spawn < 0 {
		t.Fatal("no original Goblin placement")
	}
	gear, medicine := loadPixelEntryGear(t), loadPixelMedicineFixture(t)
	f := newPassFlowFixture(t, 516)
	role, peer := f.role(t, "StarterDuel", 1, 4), f.role(t, "StarterPeer", 1, 4)
	ctx := context.Background()
	start := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	owner := storage.PixelFatigueOwner{Account: role.AccountID, Role: role.ID, Source: role.ConfigVersion, Season: "1796342400"}
	other := owner
	other.Role = peer.ID
	day := start.Format(time.DateOnly)
	rev := f.store.Database().Revision()
	if _, p, err := resumePixelColdTrial(ctx, f.store, owner, cfg.Pixel, medicine, gear, town, combat, day, start); err == nil ||
		len(p.Payload) != 0 || f.store.Database().Revision() != rev {
		t.Fatal("resume armed an uninitialized cold trial")
	}
	if _, p, err := bootstrapPixelColdTrial(ctx, f.store, owner, cfg.Pixel, medicine, gear, town, catalog.PixelStarterCombat{}, day, start); err == nil ||
		len(p.Payload) != 0 || f.store.Database().Revision() != rev {
		t.Fatal("unverified starter sources initialized a cold trial")
	}
	v, prime, err := bootstrapPixelColdTrial(ctx, f.store, owner, cfg.Pixel, medicine, gear, town, combat, day, start)
	if err != nil {
		t.Fatal(err)
	}
	s, err := protocol.DecodePixelSnapshot(prime.Payload)
	if err != nil || prime.ID != 2157 || !s.OpenRefreshEnabled() || s.Gold() != 500 || s.AvatarTemplate() != 0 ||
		s.Progress() != (protocol.PixelSnapshotProgress{Level: 1, Fatigue: 156}) || s.Equipment() != [4]uint16{1001} ||
		!slicesEqualStarterStack(s.Stacks()) {
		t.Fatalf("wrong starter cold notification: %v", err)
	}
	view, err := v.query(ctx, f.store, owner, day, "", start, protocol.CmdEventQuery, makeEventCMD(617, 10))
	if err != nil || len(view) != 2 || view[0].ID != 2157 || view[1].ID != protocol.CmdEventQuery ||
		!bytes.Equal(prime.Payload, view[0].Payload) {
		t.Fatalf("cold start did not lead to the native opening refresh: %v", err)
	}
	rev = f.store.Database().Revision()
	if _, p, err := bootstrapPixelColdTrial(ctx, f.store, owner, cfg.Pixel, medicine, gear, town, combat, day, start); err == nil ||
		len(p.Payload) != 0 || f.store.Database().Revision() != rev {
		t.Fatal("cold entry granted the starter loadout twice")
	}
	scene, err := newPixelSourceDuel(f.store, v, roster, combat)
	if err != nil {
		t.Fatal(err)
	}
	key, err := scene.stage(ctx, owner, day, spawn, start)
	if err != nil || key == [16]byte{} || f.store.Database().Revision() != rev {
		t.Fatalf("could not stage the first stock Goblin: %v", err)
	}
	p := roster.Spawns[spawn]
	if _, err := scene.starterContact(other, key, 1, false, p.X, p.Y, start.Add(time.Millisecond)); err == nil {
		t.Fatal("different role dealt damage")
	}
	if _, err := scene.starterContact(owner, key, 1, false, p.X+91, p.Y, start.Add(time.Millisecond)); err == nil {
		t.Fatal("out-of-range strike hit")
	}
	if err := scene.noteServerHit(key, 1, 1040, start.Add(time.Millisecond)); err == nil {
		t.Fatal("raw fixture damage bypassed the original formula")
	}
	body := makeEventCMD(617, 4, p.Monster)
	if packets, changed, err := scene.report(ctx, owner, day, start, protocol.CmdEventQuery, body); err == nil || changed || len(packets) != 0 {
		t.Fatal("client result substituted for a source KO")
	}
	warm := start.Add(time.Second)
	got, err := scene.starterContact(owner, key, 1, true, p.X, p.Y, warm)
	if err != nil || got.Damage < 74 || got.Damage > 127 || got.PlayerHP != 1000-got.Damage || got.MonsterHP != 1040 {
		t.Fatalf("bad Goblin strike: %+v %v", got, err)
	}
	if _, err := scene.starterContact(owner, key, 2, true, p.X, p.Y, warm.Add(time.Millisecond)); err == nil {
		t.Fatal("Goblin bypassed the source attack interval")
	}
	fin := warm
	for id := uint32(2); got.MonsterHP != 0 && id <= 10; id++ {
		fin = fin.Add(time.Second)
		got, err = scene.starterContact(owner, key, id, false, p.X, p.Y, fin)
		if err != nil || got.Damage < 120 || got.Damage > 207 {
			t.Fatalf("bad original starter strike: %+v %v", got, err)
		}
	}
	if got.MonsterHP != 0 {
		t.Fatal("original strike arithmetic did not finish the source encounter")
	}
	if f.store.Database().Revision() != rev {
		t.Fatal("unreported combat touched persistent state")
	}
	packets, first, err := scene.report(ctx, owner, day, fin, protocol.CmdEventQuery, body)
	if err != nil || !first || len(packets) != 2 || packets[0].ID != 2157 || packets[1].ID != 681 {
		t.Fatalf("combat settlement did not follow native report: %v", err)
	}
	done, err := protocol.DecodePixelSnapshot(packets[0].Payload)
	if err != nil || done.Progress() != (protocol.PixelSnapshotProgress{Level: 1, EXP: 51, Fatigue: 153}) {
		t.Fatalf("settlement drifted: %+v %v", done.Progress(), err)
	}
	rev = f.store.Database().Revision()
	if again, changed, err := scene.report(ctx, owner, day, fin, protocol.CmdEventQuery, body); err != nil ||
		changed || len(again) != 2 || !bytes.Equal(again[0].Payload, packets[0].Payload) || f.store.Database().Revision() != rev {
		t.Fatal("repeat report did not return the same result without duplicate credit")
	}
	if _, q, err := resumePixelColdTrial(ctx, f.store, owner, cfg.Pixel, medicine, gear, town, combat, day, fin); err != nil ||
		!bytes.Equal(q.Payload, packets[0].Payload) || f.store.Database().Revision() != rev {
		t.Fatalf("reconstructing the original town lost committed post-combat state: %v", err)
	}
	if _, q, err := resumePixelColdTrial(ctx, f.store, other, cfg.Pixel, medicine, gear, town, combat, day, fin); err == nil ||
		len(q.Payload) != 0 || f.store.Database().Revision() != rev {
		t.Fatal("reconstructing town transferred ownership")
	}
	stored, err := f.store.LiveCharacter(role.AccountID, role.ID)
	if err != nil || !bytes.Equal(role.State, stored.State) {
		t.Fatal("isolated combat changed the ordinary role")
	}
}

func slicesEqualStarterStack(s []protocol.PixelSnapshotStack) bool {
	return len(s) == 1 && s[0] == (protocol.PixelSnapshotStack{Item: 1001, Amount: 1})
}
