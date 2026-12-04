package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
)

func loadWisdomTerminalFixture(t *testing.T, c catalog.DungeonCatalog, admission catalog.WisdomAdmissionSpec) (
	catalog.WisdomTerminalSpec, catalog.ScriptRecord, catalog.ScriptRecord, catalog.ScriptRecord,
) {
	t.Helper()
	root := os.Getenv("US100_TEST_WISDOM_TERMINAL_SOURCE")
	if root == "" {
		t.Skip("original Wisdom terminal object, MOB and ETC exports required")
	}
	read := func(rel, path, hash string) catalog.ScriptRecord {
		t.Helper()
		base := filepath.Join(root, rel)
		raw, err := os.ReadFile(base + ".bin")
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != hash {
			t.Fatalf("incorrect Wisdom terminal raw source: %s %v", rel, err)
		}
		tokens, err := os.ReadFile(base + ".tokens.json")
		s := catalog.ScriptRecord{Path: path, SHA256: hash}
		if err != nil || json.Unmarshal(tokens, &s.Cells) != nil {
			t.Fatalf("incorrect Wisdom terminal typed source: %s %v", rel, err)
		}
		return s
	}
	pillar := read("core-scripts/00-hellpillar.obj", "passiveobject/kcontents3/hell/obj/hellpillar.obj", "8ff828a0cc58704add1332a26ec4617612b07af670c7d1cea3b72d1f61638361")
	dummy := read("core-scripts/01-dummy.mob", "monster/kcontents3/hell/dummy/dummy.mob", "11c9290b36a39a302f1a83c210650d7b82dfad37bfe270909fde0341e6ccf8d1")
	groups := read("source-indices/02-hellparty.etc", "etc/hellparty.etc", "d3007f62e317c0fde0dc26b67106af7ad17545bc0086e242bd776b57ae6ac9f0")
	profile, err := catalog.ParseHistoricalWisdomTerminal(admission, c, pillar, dummy, groups)
	if err != nil {
		t.Fatal(err)
	}
	return profile, pillar, dummy, groups
}

func TestWisdomHistoricalTerminalUsesPaidEntryAndExactFixture(t *testing.T) {
	c, admission := loadWisdomAdmissionFixture(t)
	profile, pillar, dummy, groups := loadWisdomTerminalFixture(t, c, admission)
	f := newPassFlowFixture(t, 516)
	ctx := context.Background()
	role := f.role(t, "WisdomPillar", 1, 4, inventory.BagItem{Slot: 65, Template: catalog.WisdomTicketTemplate, Amount: 18})
	peer := f.role(t, "WisdomPeer", 1, 4)
	run, _, err := prepareWisdomReplayRoom(c, admission, protocol.DungeonSelection{ID: catalog.WisdomDungeonID}, 100)
	if err != nil {
		t.Fatal(err)
	}
	scope := events.WisdomTerminalScope{Account: f.account, Role: role.ID, Source: admission.Source(), Run: run.RunID, Room: catalog.WisdomDungeonBoss}
	display := events.WisdomTerminalActor{Instance: 1100, Template: catalog.WisdomPillarTemplate}
	if profile.PillarHP() != 5000 {
		t.Fatal("archived Wisdom pillar health was not imported")
	}
	for i := range pillar.Cells {
		if pillar.Cells[i].Text == "[hitable arcade scroll create trigger]" {
			pillar.Cells[i+1].Value = 1
		}
	}
	if _, err := catalog.ParseHistoricalWisdomTerminal(admission, c, pillar, dummy, groups); err == nil {
		t.Fatal("corrupted source pillar trigger accepted")
	}
	var fixed []events.WisdomTerminalActor
	triggerCounts := [3]int{}
	for i, m := range profile.Mobs() {
		fixed = append(fixed, events.WisdomTerminalActor{Instance: uint16(4096 + i), Template: m.Template})
		triggerCounts[m.Trigger]++
	}
	if triggerCounts != [3]int{0, 10, 10} {
		t.Fatalf("incorrect original cohorts: %v", triggerCounts)
	}
	var waves [3]events.WisdomTerminalWave
	for i, id := range [...]uint16{225, 227, 229} {
		g, found := profile.Group(id)
		if !found {
			t.Fatal("source wave missing")
		}
		waves[i].Group = id
		for n, template := range g.Templates {
			waves[i].Actors = append(waves[i].Actors, events.WisdomTerminalActor{Instance: uint16(6000 + 10*i + n), Template: template})
		}
	}
	wrong := waves
	wrong[2] = events.WisdomTerminalWave{Group: 230, Actors: []events.WisdomTerminalActor{{Instance: 7001, Template: 109010633}}}
	if _, err := events.OpenWisdomTerminalReplay(profile, scope, display, fixed, wrong); err == nil {
		t.Fatal("zero-weight source row chosen for an isolated replay")
	}
	wrong = waves
	wrong[1].Actors = []events.WisdomTerminalActor{{Instance: fixed[0].Instance, Template: 109010634}}
	if _, err := events.OpenWisdomTerminalReplay(profile, scope, display, fixed, wrong); err == nil {
		t.Fatal("shared instance ID duplicated a map enemy")
	}
	complete := func(who events.WisdomTerminalScope, fixtureID uint16) events.WisdomTerminalClear {
		t.Helper()
		e, err := events.OpenWisdomTerminalReplay(profile, who, display, fixed, waves)
		if err != nil {
			t.Fatal(err)
		}
		marker := events.WisdomTerminalActor{Instance: fixtureID, Template: catalog.WisdomFixtureTemplate}
		if _, hit := e.ApplyResolvedPillarHit(who, display, 1, profile.PillarHP()); hit || e.ConfirmTerminalSpawn(who, 231, marker) {
			t.Fatal("premature terminal before combat")
		}
		others := who
		others.Room = catalog.WisdomDungeonStart
		if e.ConfirmCombatDeath(others, fixed[0]) || e.ConfirmCombatDeath(who, marker) {
			t.Fatal("different room or dynamic clear marker counted as combat")
		}
		for _, a := range fixed {
			if !e.ConfirmCombatDeath(who, a) || e.ConfirmCombatDeath(who, a) {
				t.Fatal("duplicate or rejected source combat death")
			}
		}
		for _, wave := range waves {
			for _, a := range wave.Actors {
				if !e.ConfirmCombatDeath(who, a) {
					t.Fatal("source wave actor not accepted")
				}
			}
		}
		if e.ConfirmTerminalSpawn(who, 229, marker) ||
			e.ConfirmTerminalSpawn(who, 231, events.WisdomTerminalActor{Instance: fixed[0].Instance, Template: marker.Template}) ||
			!e.ConfirmTerminalSpawn(who, 231, marker) {
			t.Fatal("incorrect terminal spawn identity gate")
		}
		if _, ok := e.ConfirmFixtureClear(who, marker, true); ok {
			t.Fatal("fixture cleared before pillar")
		}
		if _, hit := e.ApplyResolvedPillarHit(others, display, 1, profile.PillarHP()); hit {
			t.Fatal("wrong room damaged the pillar")
		}
		nonPillar := events.WisdomTerminalActor{Instance: marker.Instance, Template: display.Template}
		if _, hit := e.ApplyResolvedPillarHit(who, nonPillar, 1, profile.PillarHP()); hit {
			t.Fatal("wrong instance damaged the pillar")
		}
		if _, hit := e.ApplyResolvedPillarHit(who, display, 1, 0); hit {
			t.Fatal("zero damage consumed a sequence")
		}
		if _, hit := e.ApplyResolvedPillarHit(who, display, 2, profile.PillarHP()); hit {
			t.Fatal("out-of-order damage applied")
		}
		if hit, ok := e.ApplyResolvedPillarHit(who, display, 1, profile.PillarHP()-1); !ok || hit.Broken || hit.HP != 1 {
			t.Fatalf("partial hit should leave one HP: %+v %t", hit, ok)
		}
		if _, hit := e.ApplyResolvedPillarHit(who, display, 1, profile.PillarHP()); hit {
			t.Fatal("duplicated damage applied")
		}
		if _, ok := e.ConfirmFixtureClear(who, marker, true); ok {
			t.Fatal("almost-destroyed pillar minted a clear")
		}
		want := events.WisdomPillarHitResult{Damage: 1, Broken: true}
		var hits sync.WaitGroup
		last := make(chan events.WisdomPillarHitResult, 5)
		for range cap(last) {
			hits.Add(1)
			go func() {
				defer hits.Done()
				if hit, ok := e.ApplyResolvedPillarHit(who, display, 2, ^uint32(0)); ok {
					last <- hit
				}
			}()
		}
		hits.Wait()
		close(last)
		if len(last) != 1 || <-last != want {
			t.Fatal("the last hit did not settle once or clamp overkill to the remaining HP")
		}
		if _, hit := e.ApplyResolvedPillarHit(who, display, 3, 1); hit {
			t.Fatal("broken pillar accepted another hit")
		}
		if _, ok := e.ConfirmFixtureClear(who, marker, false); ok {
			t.Fatal("fixture credited as a player kill")
		}
		p, ok := e.ConfirmFixtureClear(who, marker, true)
		if !ok {
			t.Fatal("did not receive scripted clear proof")
		}
		if _, ok := e.ConfirmFixtureClear(who, marker, true); ok {
			t.Fatal("duplicated clear proof")
		}
		return p
	}
	clear := complete(scope, 7000)
	if ok, err := f.store.CommitHistoricalWisdomReplayClear(ctx, admission, clear); ok || err == nil {
		t.Fatal("unpaid run received a clear")
	}
	const model = "wisdom-terminal-replay"
	qid := catalog.WisdomDungeonQuest
	if _, err = f.store.AcceptQuest(ctx, f.account, role.ID, qid, admission.Source(), 96, 110, nil, 0, model); err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.CommitQuestReward(ctx, f.account, role.ID, qid, admission.Source(), model, model,
		func(c storage.Character) (json.RawMessage, json.RawMessage, error) {
			return c.State, json.RawMessage(`{}`), nil
		}); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2020, 7, 1, 11, 0, 0, 0, time.UTC)
	r := storage.WisdomReplayAdmission{Run: run.RunID, Day: at.Format(time.DateOnly), Limit: 156,
		Dungeon: catalog.WisdomDungeonID, Worldmap: catalog.WisdomDungeonWorldmap, StartMap: run.Room.Map, Now: at}
	saved, _, err := f.store.AdmitHistoricalWisdomReplay(ctx, f.account, role.ID, admission, r, spendWisdomReplayTickets)
	if err != nil {
		t.Fatal(err)
	}
	other := scope
	other.Role = peer.ID
	if ok, err := f.store.CommitHistoricalWisdomReplayClear(ctx, admission, complete(other, 7000)); ok || err == nil {
		t.Fatal("other role inherited the paid receipt")
	}
	var wg sync.WaitGroup
	answers := make(chan bool, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := f.store.CommitHistoricalWisdomReplayClear(ctx, admission, clear)
			if err != nil {
				t.Error(err)
			}
			answers <- ok
		}()
	}
	wg.Wait()
	close(answers)
	n := 0
	for ok := range answers {
		if ok {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("applied %d terminal clear receipts, want one", n)
	}
	if ok, err := f.store.CommitHistoricalWisdomReplayClear(ctx, admission, complete(scope, 7001)); ok || err == nil {
		t.Fatal("conflicting fixture rewrote a committed clear")
	}
	got, err := f.store.LiveCharacter(f.account, role.ID)
	if err != nil || !bytes.Equal(got.State, saved.State) {
		t.Fatal("terminal clear paid out inventory or modified ordinary state")
	}
	t.Run("fragment_ground_and_atomic_pickup", func(t *testing.T) {
		verifyWisdomFragmentReplay(t, f, c, admission, scope, clear)
	})
}
