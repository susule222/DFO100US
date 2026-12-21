package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/db100"
	"dfolan/internal/dungeon"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/loot"
	"dfolan/internal/storage"
	"dfolan/internal/world"
)

func TestSpacetimeNativeFinaleRouteAndRealBoxGrant(t *testing.T) {
	bundle, receipt := os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE"), os.Getenv("US100_TEST_SPACETIME_CLIENT_RECEIPT")
	if bundle == "" || receipt == "" {
		t.Skip("requires the source bundle and matching Spacetime window candidate")
	}
	window, err := loadSpacetimeClientWindow(receipt)
	if err != nil {
		t.Fatal(err)
	}
	lootData, err := catalog.LoadLoot(filepath.Join("..", "..", "configs", "us100", "loot.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	v, err := loadSpacetimeRuntime(bundle, lootData.Source.Checksum, 3)
	if err != nil {
		t.Fatal(err)
	}
	v.client = window
	weekly := window.rewardSprites && v.hasWeeklyWindow()
	v.weeklyStages = weekly
	now := window.start.Add(time.Minute)
	ctx := context.Background()
	dir := t.TempDir()
	s, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(dir, "native-finale.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err = s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	account, err := s.DevelopmentAccount(ctx, "native-finale-test")
	if err != nil {
		t.Fatal(err)
	}
	role, err := s.CreateCharacter(ctx, storage.Character{AccountID: account, Name: "FinaleOne", ConfigVersion: v.catalog.Source.Checksum,
		State: json.RawMessage(`{"level":100}`)}, 20)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 42
	pol := events.Neutral()
	pol.Spacetime = events.SummerAttendancePolicy{Enabled: true, StartsAt: window.start.Format(time.RFC3339), EndsAt: window.end.Format(time.RFC3339)}
	eventsPath := filepath.Join(dir, "events.json")
	j, _ := json.Marshal(pol)
	if err = os.WriteFile(eventsPath, j, 0600); err != nil {
		t.Fatal(err)
	}
	pos := storage.WorldPosition{Town: 39, Area: 0, X: 2210, Y: 246}
	baseWorld := catalog.WorldCatalog{Source: v.catalog.Source, Areas: map[string]catalog.WorldArea{
		catalog.AreaKey(39, 0): {Town: 39, Area: 0, Walkable: [][4]int32{{16, 176, 3540, 280}}},
		catalog.AreaKey(40, 0): {Town: 40, Area: 0, Walkable: [][4]int32{{16, 176, 3540, 400}}},
	}}
	w := &worldSession{account: account, role: role, level: 100, state: storage.WorldState{Position: pos}, eventsPath: eventsPath, dungeons: &v.catalog,
		spacetime: v, characters: &character.Service{Store: s}, service: &world.Service{Store: s, Catalog: baseWorld},
		fatigue: &character.FatigueService{Store: s, Rules: character.FatigueRules{DailyLimit: 156, RoomCost: 1}, Location: time.UTC, EventsPath: eventsPath},
		loot: &loot.Service{Store: s, Catalog: lootData, BagRules: inventory.BagRules{Source: role.ConfigVersion, MissingStackLimit: 1000,
			Slots: map[string][2]uint16{"[throw]": {65, 120}, "[material]": {121, 176}}, SlotAliases: map[string]string{"[booster selection]": "[throw]"}}}}
	const intro, finale, entry = catalog.SpacetimeIntroQuestID, catalog.SpacetimeFinalQuestID, catalog.SpacetimeFinalDungeon
	boxTpl := catalog.SpacetimeFinalReward
	withBag := func(key string, edit func(inventory.Bag) (inventory.Bag, error)) {
		t.Helper()
		saved, applied, err := s.CommitCharacterEvent(ctx, account, role.ID, role.ConfigVersion, key, "spacetime-test-fixture", func(c storage.Character) (json.RawMessage, json.RawMessage, error) {
			b, err := inventory.ReadBag(c.State)
			if err != nil {
				return nil, nil, err
			}
			b, err = edit(b)
			if err != nil {
				return nil, nil, err
			}
			state, err := inventory.SaveBag(c.State, b)
			return state, json.RawMessage(`{}`), err
		})
		if err != nil || !applied {
			t.Fatalf("fixture %s: %t %v", key, applied, err)
		}
		saved.WireID = w.role.WireID
		w.role = saved
	}
	call := func(id uint16, op storage.SpacetimeQuestOp) []outboundPacket {
		t.Helper()
		plan, err := w.handleSpacetimeQuest(ctx, id, op, now)
		if err != nil || len(plan) < 3 {
			t.Fatalf("quest %d step %d: %+v %v", id, op, plan, err)
		}
		return plan
	}
	base, _ := buildActiveEventsPayload(pol, now, false, false)
	active, _ := buildActiveEventsPayload(pol, now, false, w.spacetimeAdvertised(pol, now))
	if bytes.Equal(base, active) || w.spacetimeAdvertised(pol, window.end) {
		t.Fatal("native EventManager presence did not follow the matched opt-in window")
	}
	v.client = spacetimeClientWindow{}
	if _, err := w.handleSpacetimeQuest(ctx, intro, storage.SpacetimeQuestAccept, now); err == nil {
		t.Fatal("accepted from an unpaired client candidate")
	}
	v.client = window
	// Remote accept from Quest Book (e.g. West Coast) is valid for [special] account quest 12601,
	// while [meet npc] 100001529 still requires Hendon Myre (Town 39, Area 0).
	w.state.Position = storage.WorldPosition{Town: 40, Area: 0, X: 1701, Y: 346}
	if p := call(intro, storage.SpacetimeQuestAccept); p[0].ID != 31 {
		t.Fatal("missing native accept ACK from remote town")
	}
	if _, err := w.handleSpacetimeQuest(ctx, intro, storage.SpacetimeQuestMeet, now); err == nil {
		t.Fatal("met Hendon Traveler from another town")
	}
	w.state.Position = pos
	call(intro, storage.SpacetimeQuestMeet)
	call(intro, storage.SpacetimeQuestHandIn)
	if bag, err := inventory.ReadBag(w.role.State); err != nil || bag.Gold != 100 {
		t.Fatalf("intro did not credit source gold: %+v %v", bag, err)
	}
	if _, err := w.handleSpacetimeQuest(ctx, finale, storage.SpacetimeQuestAccept, now); err == nil {
		t.Fatal("accepted before the first eight story steps")
	}
	season := events.SummerSeasonKey(window.start)
	enter := func(id uint32) []outboundPacket {
		t.Helper()
		if _, err := w.openSpacetimeGate(id, now); err != nil {
			t.Fatalf("CMD 15 route %d: %v", id, err)
		}
		w.selectingDungeon = true
		run, plan, err := w.selectSpacetimeDungeon(protocol.DungeonSelection{ID: id}, now)
		if err != nil || len(plan) < 4 || plan[0].ID != 16 {
			t.Fatalf("CMD 16 route %d: %+v %v", id, plan, err)
		}
		stage := v.stageAt(window.start, now)
		idx := slices.IndexFunc(plan, func(p outboundPacket) bool { return p.Kind == 0 && p.ID == protocol.NotiSpacetimeStatus })
		if w.spacetimeRunStage != stage || idx < 0 || len(plan[idx].Payload) != 8 || plan[idx].Payload[4] != stage {
			t.Fatalf("paid run and NOTI2163 differ on stage %d", stage)
		}
		w.activeDungeon, w.selectingDungeon = run, false
		return plan
	}
	var terminalCheck func([]outboundPacket)
	clear := func(id uint32) {
		t.Helper()
		run := w.activeDungeon
		// Search source coordinates; several story dungeons snake or run right to left.
		route := [][2]byte{run.Maze.Start}
		prev := map[[2]byte][2]byte{run.Maze.Start: run.Maze.Start}
		for i := 0; i < len(route); i++ {
			at := route[i]
			for _, r := range run.Maze.Rooms {
				to := [2]byte{r.X, r.Y}
				dx, dy := int(at[0])-int(to[0]), int(at[1])-int(to[1])
				if _, seen := prev[to]; !seen && dx*dx+dy*dy == 1 {
					prev[to] = at
					route = append(route, to)
				}
			}
		}
		if _, ok := prev[run.Maze.Boss]; !ok {
			t.Fatalf("no path to terminal in route %d", id)
		}
		route = nil
		for to := run.Maze.Boss; to != run.Maze.Start; to = prev[to] {
			route = append(route, to)
		}
		slices.Reverse(route)
		for i := 0; ; i++ {
			w.activeDungeon.Loaded = true
			actors := slices.Clone(w.activeDungeon.Monsters)
			// Trigger the sandglass only after ordinary combat in the room.
			slices.SortStableFunc(actors, func(a, b protocol.DungeonMonster) int {
				rank := func(m protocol.DungeonMonster) int {
					if m.Template == v.fixtures[id] {
						return 1
					}
					return 0
				}
				return rank(a) - rank(b)
			})
			for _, enemy := range actors {
				if enemy.NonCombat && enemy.Template != v.fixtures[id] {
					continue
				}
				killer := w.role.WireID
				if enemy.Template == v.fixtures[id] {
					killer = 65535
				}
				death := make([]byte, 64)
				binary.LittleEndian.PutUint32(death, uint32(enemy.Entity))
				binary.LittleEndian.PutUint16(death[4:], killer)
				got, err := w.monsterDeath(death)
				if err != nil {
					t.Fatalf("route %d map %d template %d: %v", id, w.activeDungeon.Room.Map, enemy.Template, err)
				}
				if terminalCheck != nil && enemy.Template == v.fixtures[id] {
					terminalCheck(got)
				}
			}
			if i == len(route) {
				break
			}
			p := make([]byte, 144)
			p[0], p[1] = route[i][0], route[i][1]
			next, _, err := w.moveDungeonRoom(p)
			if err != nil {
				t.Fatalf("route %d move %v: %v", id, route[i], err)
			}
			w.activeDungeon = next
		}
		if !w.spacetimeTerminalCleared() {
			t.Fatalf("source terminal did not clear route %d", id)
		}
	}
	if window.rewardSprites {
		const normal = 100002990
		if _, err := w.openSpacetimeGate(normal, now); err == nil {
			t.Fatal("opened a no-ticket normal run")
		}
		withBag("fixture:both-source-tickets", func(b inventory.Bag) (inventory.Bag, error) {
			// Put the account-bound ticket at a lower index to check that
			// server consumption follows original item priority, not slot order.
			for _, tpl := range []uint32{catalog.SpacetimeTicketAccount, catalog.SpacetimeTicketBound} {
				var err error
				amount := uint32(1)
				if tpl == catalog.SpacetimeTicketAccount {
					amount = 89 // Temporary fixture inventory, not server-side ticket distribution.
				}
				b, _, err = b.Add(v.tickets, w.loot.BagRules, tpl, amount)
				if err != nil {
					return b, err
				}
			}
			return b, nil
		})
		if weekly {
			changeover := window.start.Add(7 * 24 * time.Hour)
			rev := s.Database().Revision()
			before := bytes.Clone(w.role.State)
			if _, err := w.openSpacetimeGate(normal, changeover.Add(-time.Second)); err != nil || w.spacetimePermit.stage != 1 {
				t.Fatalf("missing stage-1 pre-boundary permit: %v", err)
			}
			w.selectingDungeon = true
			if _, _, err := w.selectSpacetimeDungeon(protocol.DungeonSelection{ID: normal}, changeover); err == nil ||
				s.Database().Revision() != rev || !bytes.Equal(w.role.State, before) {
				t.Fatal("pre-boundary permit charged a ticket or fatigue in the next stage")
			}
			w.selectingDungeon = false
			if p := w.syncSpacetimeStatus(pol, now, true); len(p) != 1 || p[0].Payload[4] != 1 {
				t.Fatal("first login did not advertise weekly stage 1")
			}
		}
		plan := enter(normal)
		if len(plan) != 6 || plan[1].ID != 14 || w.activeDungeon.Room.Map != 100006497 {
			t.Fatalf("normal ticket admission: %+v", plan)
		}
		b, err := inventory.ReadBag(w.role.State)
		if err != nil || len(b.Items) != 1 || b.Items[0].Template != catalog.SpacetimeTicketAccount || b.Items[0].Amount != 89 {
			t.Fatalf("wrong ticket spent: %+v %v", b.Items, err)
		}
		if _, err := w.settleSpacetimeNormal(ctx); err == nil {
			t.Fatal("credited normal run without clearing")
		}
		if len(v.sourceDrops.Equipment) != 0 {
			const sourceEpisode = 100002990
			run := w.activeDungeon
			base, err := inventory.LoadEquipmentCatalog(filepath.Join("..", "..", "configs", "us100", "equipment.generated.json"), role.ConfigVersion)
			if err != nil {
				t.Fatal(err)
			}
			w.loot.BagRules.EquipmentSlots = [2]uint16{9, 64}
			w.loot.Rules.Model = "spacetime-terminal-test"
			w.loot.Equipment, err = v.configureTerminalDrops(base, w.loot.BagRules)
			if err != nil {
				t.Fatal(err)
			}
			if proof := os.Getenv("US100_TEST_SPACETIME_DROP_PROOF"); proof != "" {
				if err := v.verifyTerminalDropProof(proof); err != nil {
					t.Fatal(err)
				}
			}
			if len(v.terminalDrops.tables) != 26 || len(v.terminalDrops.material.Items) != 9 || len(v.terminalDrops.blocked) != 5 ||
				len(w.loot.Equipment.DropPool()) != len(base.DropPool()) || len(w.loot.Equipment.RewardPool()) != len(base.RewardPool()) {
				t.Fatal("terminal setup leaked into ordinary rewards or ignored historical material expiry")
			}
			want := v.rules.DropPools[1].Items[0]
			if base.Has(want) || !w.loot.Equipment.Has(want) || w.drops != nil {
				t.Fatal("terminal gear identity was lost or assigned before the room cleared")
			}
			terminal := storage.SpacetimeTerminalDrop{DungeonID: sourceEpisode, Room: 0, Fixture: v.fixtures[sourceEpisode], Stage: w.spacetimeRunStage}
			for _, room := range run.Maze.Rooms {
				if [2]byte{room.X, room.Y} == run.Maze.Boss {
					terminal.Room = room.Map
				}
			}
			choose := func() (events.SpacetimeDropAward, error) {
				return events.SpacetimeDropAward{Template: want, Amount: 1}, nil
			}
			if _, err := s.RecordSpacetimeTerminalDrop(ctx, account, role.ID, role.ConfigVersion, season,
				"00000000000000000000000000000000", v.rules, terminal, choose); err == nil {
				t.Fatal("created a reward without a paid admission")
			}
			// Fix the outcome for this replay only; the live opt-in path calls
			// the audited rarity/era table and does not accept a client item ID.
			if _, err := s.RecordSpacetimeTerminalDrop(ctx, account, role.ID, role.ConfigVersion, season, run.RunID, v.rules, terminal, choose); err != nil {
				t.Fatal(err)
			}
			if got, err := w.spacetimeTerminalDrops(1); err != nil || len(got) != 0 || w.drops != nil {
				t.Fatal("durable reward published before the native terminal")
			}
			terminalCheck = func(plan []outboundPacket) {
				var dropObj uint32
				for _, packet := range plan {
					if packet.ID == 38 && len(packet.Payload) == 4+protocol.US224SceneDropRecordSize+4 &&
						binary.LittleEndian.Uint16(packet.Payload[2:]) == 1 {
						dropObj = binary.LittleEndian.Uint32(packet.Payload[4:])
					}
				}
				if dropObj == 0 || len(w.drops.Objects) != 1 || w.drops.Objects[dropObj].Award.Template != want {
					t.Fatal("source terminal did not publish exactly one owned equipment object")
				}
				foreign := w.role
				foreign.WireID++
				req := protocol.PickupRequest{Object: dropObj}
				if _, err := w.loot.ResolvePickup(foreign, w.drops, w.activeDungeon, req); err == nil {
					t.Fatal("foreign scene actor could pick up the event result")
				}
				wirePickup := make([]byte, 21)
				binary.LittleEndian.PutUint32(wirePickup, dropObj)
				for i := range 2 {
					out, err := w.pickup(wirePickup)
					if err != nil || len(out) != 3-i {
						t.Fatalf("terminal pickup %d: %+v / %v", i, out, err)
					}
				}
				bag, err := inventory.ReadBag(w.role.State)
				if err != nil || len(bag.Equipment) != 1 || bag.Equipment[0].Template != want {
					t.Fatalf("terminal reward wasn't durably packed once: %+v, %v", bag.Equipment, err)
				}
				if _, err := s.RecordSpacetimeTerminalDrop(ctx, account, role.ID, role.ConfigVersion, season, run.RunID,
					v.rules, terminal, func() (events.SpacetimeDropAward, error) {
						t.Fatal("durable terminal was rerolled")
						return events.SpacetimeDropAward{}, nil
					}); err != nil {
					t.Fatal(err)
				}
			}
		}
		clear(normal)
		terminalCheck = nil
		v.terminalDrops, w.drops = nil, nil
		result := make([]byte, 113)
		result[3] = 1
		binary.LittleEndian.PutUint16(result[4:], w.role.WireID)
		w.completionSent = true // Dispatcher marks this after sending the terminal packet.
		if packets, err := w.dungeonResult(result); err != nil || len(packets) != 4 || packets[2].ID != 35 || packets[3].ID != protocol.NotiSpacetimeStatus {
			t.Fatalf("normal result dispatch: %+v %v", packets, err)
		}
		w.completionSent = false
		for range 2 { // Replayed terminal does not add a second 10 energy.
			if packets, err := w.settleSpacetimeNormal(ctx); err != nil || len(packets) != 1 || packets[0].ID != protocol.NotiSpacetimeStatus {
				t.Fatalf("normal settlement: %+v %v", packets, err)
			}
		}
		p, err := s.ReadSpacetimeProgress(account, role.ID, season)
		if err != nil || p.Energy != 10 || p.CompletedStory != 0 {
			t.Fatalf("unexpected normal progression: %+v %v", p, err)
		}
		w.activeDungeon, w.state.Position = nil, pos
		for chapter, story := range v.rules.Story {
			if !weekly {
				v.stage = uint8(chapter/3 + 1)
			}
			now = window.start.AddDate(0, 0, 7*(chapter/3)+chapter%3).Add(time.Minute)
			if weekly && (chapter == 3 || chapter == 6) {
				packets := w.syncSpacetimeStatus(pol, now, false)
				if len(packets) != 1 || packets[0].Payload[4] != uint8(chapter/3+1) || len(w.syncSpacetimeStatus(pol, now, false)) != 0 {
					t.Fatalf("no once-only refresh for weekly chapter %d", chapter)
				}
			}
			needs := 10
			if chapter == 0 {
				needs-- // Prior real paid clear earned the first 10 points.
			}
			for j := range needs {
				id := uint32(normal) + uint32((chapter+j)%9)
				enter(id)
				clear(id)
				if _, err := w.settleSpacetimeNormal(ctx); err != nil {
					t.Fatal(err)
				}
				w.activeDungeon = nil
			}
			p, err := s.ReadSpacetimeProgress(account, role.ID, season)
			if err != nil || p.Energy != 100 || p.CompletedStory != uint32(chapter) {
				t.Fatalf("before chapter %d: %+v %v", chapter+1, p, err)
			}
			if story.Dungeon == entry {
				break // Existing independent finale assertions handle chapter nine.
			}
			enter(story.Dungeon)
			clear(story.Dungeon)
			settleAt := now
			if weekly && (chapter == 2 || chapter == 5) {
				// A previously paid and cleared run can submit its existing
				// story after changeover, without relabelling its receipt.
				settleAt = window.start.Add(7 * 24 * time.Hour * time.Duration(1+chapter/3))
				if p := w.syncSpacetimeStatus(pol, settleAt, false); len(p) != 0 || v.stageAt(window.start, settleAt) != w.spacetimeRunStage+1 {
					t.Fatal("the new stage replaced a paid run's old stage")
				}
			}
			if _, err := w.handleSpacetimeStory(ctx, 681, makeEventCMD(uint32(protocol.EventIDSpacetime), 0, uint32(chapter+1)), settleAt); err != nil {
				t.Fatalf("chapter %d: %v", chapter+1, err)
			}
			f, err := s.LoadFatigueAt(ctx, account, role.ID, w.fatigue.Day(now), 156, now)
			if err != nil || f.Used != 88 {
				t.Fatalf("chapter %d charges eight FP only once per entry: %+v %v", chapter+1, f, err)
			}
			w.activeDungeon = nil
		}
	} else {
		if err := s.Database().Mutate(func(tx *db100.Tx) error {
			// Backward-compatible fixture for receipts predating the source tickets.
			return tx.Put("us224_spacetime_candidate_progress", fmt.Sprintf("%d/%d/%s", account, role.ID, season), events.SpacetimeProgress{Energy: 100, CompletedStory: 8})
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.openSpacetimeGate(entry, now); err == nil {
		t.Fatal("finale three-room route opened before accepting 12602")
	}
	call(finale, storage.SpacetimeQuestAccept)
	if _, err := w.openSpacetimeGate(entry, now); err != nil {
		t.Fatal(err)
	}
	w.selectingDungeon = true
	run, pkts, err := w.selectSpacetimeDungeon(protocol.DungeonSelection{ID: entry}, now)
	if err != nil || len(pkts) < 4 || run.Room.Map != 100007012 {
		t.Fatalf("native 15/16 entry failed: %+v %v", pkts, err)
	}
	w.activeDungeon = run
	w.selectingDungeon = false
	story := makeEventCMD(uint32(protocol.EventIDSpacetime), 0, 9)
	if _, err := w.handleSpacetimeStory(ctx, 681, story, now); err == nil {
		t.Fatal("an active quest alone was taken as a clear")
	}
	for _, x := range []byte{1, 2} {
		w.activeDungeon.Loaded = true
		move := make([]byte, 144)
		move[0] = x
		next, _, e := w.moveDungeonRoom(move)
		if e != nil {
			t.Fatalf("finale maze x=%d: %v", x, e)
		}
		w.activeDungeon = next
	}
	w.activeDungeon.Loaded = true
	if !w.activeDungeon.HasPassiveObject(109083376) || len(w.activeDungeon.Monsters) != 1 {
		t.Fatalf("missing actual source sandglass or fixture: %+v", w.activeDungeon.Monsters)
	}
	death := make([]byte, 64)
	binary.LittleEndian.PutUint32(death, uint32(w.activeDungeon.Monsters[0].Entity))
	binary.LittleEndian.PutUint16(death[4:], w.role.WireID+1)
	if _, e := w.monsterDeath(death); e == nil {
		t.Fatal("a foreign killer was taken as a native sandglass completion")
	}
	binary.LittleEndian.PutUint16(death[4:], w.role.WireID)
	if _, e := w.monsterDeath(death); e != nil || !w.spacetimeTerminalCleared() {
		t.Fatalf("native fixture did not complete final route: %v", e)
	}
	if pkts, err := w.handleSpacetimeStory(ctx, 681, story, now); err != nil || len(pkts) != 5 {
		t.Fatalf("finale does not publish ready quest: %+v %v", pkts, err)
	}
	if window.rewardSprites {
		f, err := s.LoadFatigueAt(ctx, account, role.ID, w.fatigue.Day(now), 156, now)
		if err != nil || f.Used != 88 {
			t.Fatalf("final route charged outside its eight-FP admission: %+v %v", f, err)
		}
		p, err := s.ReadSpacetimeProgress(account, role.ID, season)
		if err != nil || p.Energy != 0 || p.CompletedStory != 9 {
			t.Fatalf("after finale: %+v %v", p, err)
		}
		t.Log("all nine story routes completed through native gates, clears and story requests; 90 paid normal clears, no preseeded story state")
	}
	w.activeDungeon = nil
	w.state.Position = pos
	if pkts := call(finale, storage.SpacetimeQuestHandIn); pkts[0].ID != 34 || pkts[1].ID != 14 {
		t.Fatal("missing terminal ACK or ordinary bag update")
	}
	bag, err := inventory.ReadBag(w.role.State)
	if err != nil || len(bag.Items) != 1 || bag.Items[0].Template != boxTpl || bag.Items[0].Amount != 1 || bag.Items[0].Slot != 65 {
		t.Fatalf("terminal box was not durably credited to real ordinary bag: %+v %v", bag, err)
	}
	if _, err := w.handleSpacetimeQuest(ctx, finale, storage.SpacetimeQuestHandIn, now); err == nil {
		t.Fatal("duplicate final reward succeeded")
	}
	if _, _, _, _, _, _, err := openBoosterBox(ctx, s, w.fatigue, w.loot, account, w.role, nil, []byte{65, 0, 1, 0, 0, 0, 0, 0}, nil); err == nil {
		t.Fatal("generic booster bypassed the dedicated aura transaction")
	}
	if !window.rewardSprites {
		return
	}
	p := make([]byte, 16)
	binary.LittleEndian.PutUint16(p, 65)
	binary.LittleEndian.PutUint32(p[2:], 1)
	binary.LittleEndian.PutUint32(p[8:], catalog.SpacetimeFinalAura)
	v.client.rewardSprites = false
	if _, err := w.openSpacetimeAura(ctx, p, now); err == nil {
		t.Fatal("opened final box without exact reward resource audit")
	}
	v.client = window
	invalid := slices.Clone(p)
	binary.LittleEndian.PutUint32(invalid[8:], catalog.SpacetimeFinalAura+1)
	if _, err := w.openSpacetimeAura(ctx, invalid, now); err == nil {
		t.Fatal("accepted a different reward selection")
	}
	withBag("fixture:avatars-full", func(b inventory.Bag) (inventory.Bag, error) {
		ids := make([]uint32, inventory.AvatarBagCapacity)
		for i := range ids {
			ids[i] = catalog.SpacetimeFinalAura
		}
		b, _, err := b.AddAvatars(ids)
		return b, err
	})
	if _, err := w.openSpacetimeAura(ctx, p, now); err == nil || !w.spacetimeBoxAt(65) {
		t.Fatal("full avatar bag did not retain box and opening entitlement")
	}
	withBag("fixture:avatars-empty", func(b inventory.Bag) (inventory.Bag, error) {
		b.Avatars = nil
		return b, nil
	})
	opened, err := w.openSpacetimeAura(ctx, p, now)
	if err != nil || len(opened) != 3 || opened[0].ID != 160 || opened[1].ID != 14 || opened[2].ID != 13 ||
		binary.LittleEndian.Uint32(opened[0].Payload[14:]) != catalog.SpacetimeFinalAura {
		t.Fatalf("bad open result: %+v %v", opened, err)
	}
	bag, err = inventory.ReadBag(w.role.State)
	if err != nil || len(bag.Items) != 0 || len(bag.Avatars) != 1 || bag.Avatars[0].Template != catalog.SpacetimeFinalAura || bag.Avatars[0].RentalUntil != 0 {
		t.Fatalf("final aura not permanently in the avatar bag: %+v %+v %v", bag.Items, bag.Avatars, err)
	}
	if _, err = w.openSpacetimeAura(ctx, p, now); err == nil {
		t.Fatal("replayed final box")
	}
}

func TestSpacetimeSourceTicketChoiceBox(t *testing.T) {
	const sourceBox = 50061649
	for _, tc := range []struct {
		id, count uint32
	}{{catalog.SpacetimeTicketBound, 20}, {catalog.SpacetimeTicketAccount, 15}} {
		t.Run(fmt.Sprint(tc.id), func(t *testing.T) {
			s, svc, role := setupBoosterTestStore(t, []inventory.BagItem{{Slot: 65, Template: sourceBox, Amount: 1}})
			body := cmd160Choice(65, 1, 0, tc.id)
			saved, _, box, item, qty, applied, err := openBoosterBox(context.Background(), s, nil, svc, role.AccountID, role, []byte("owned-source-ticket-box"), body, nil)
			if err != nil || !applied || box != sourceBox || item != tc.id || qty != tc.count {
				t.Fatalf("source choice box returned %d/%d×%d applied=%t: %v", box, item, qty, applied, err)
			}
			b, err := inventory.ReadBag(saved.State)
			material := svc.BagRules.Slots["[material]"]
			if err != nil || len(b.Items) != 1 || b.Items[0].Template != tc.id || b.Items[0].Amount != tc.count ||
				b.Items[0].Slot < material[0] || b.Items[0].Slot > material[1] {
				t.Fatalf("ticket wasn't credited to the material bag: %+v %v", b.Items, err)
			}
		})
	}
}

func TestSpacetimeWelcomeMiningSuppliesOriginalAccountTicket(t *testing.T) {
	bundle := os.Getenv("US100_TEST_LEGACY_ACTIVITY_BUNDLE")
	if bundle == "" {
		t.Skip("needs the source ticket bundle")
	}
	ctx := context.Background()
	s, lootService, role := setupBoosterTestStore(t, nil)
	v, err := loadSpacetimeRuntime(bundle, role.ConfigVersion, 3)
	if err != nil {
		t.Fatal(err)
	}
	w := &worldSession{account: role.AccountID, role: role, loot: lootService, spacetime: v,
		characters: &character.Service{Store: s}, eventsPath: filepath.Join(t.TempDir(), "events.json")}
	if root := os.Getenv("US100_TEST_LEGACY_COMBINED_PREVIEW"); root != "" {
		rt, err := loadWisdomPreview(filepath.Join(root, "wisdom-combined-profile.json"))
		if err != nil {
			t.Fatal(err)
		}
		if rt.mining != nil {
			lootService.Store = s
			w.legacyBatchPreview, w.wisdom = true, rt
		}
	}
	policy := events.DefaultActive()
	policy.WeeklyDungeon.ResetWeekday = int(time.Tuesday)
	setPolicy := func() {
		b, _ := json.Marshal(policy)
		if err := os.WriteFile(w.eventsPath, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	setPolicy()
	start := time.Date(2026, time.December, 1, 3, 0, 0, 0, time.UTC)
	var nodes [][2]uint32
	for stage := range uint32(3) {
		for node := range uint32(5) {
			if stage < 2 || node < 2 {
				nodes = append(nodes, [2]uint32{stage, node})
			}
		}
	}
	var used int
	for week := range 3 {
		at := start.AddDate(0, 0, 7*week)
		w.interactiveEventInitPackets(policy, at)
		w.onInteractiveEventTick(policy, at.Add(30*time.Minute))
		// Facts supplied by the settlement path; no fake claim counts from
		// the mining packet. Cover the two other pickaxe objectives.
		w.activeDungeon = &dungeon.Session{Definition: catalog.DungeonDefinition{BasisLevel: 95}}
		for range 20 {
			w.onInteractiveEventClear(at.Add(31 * time.Minute))
		}
		w.activeDungeon = nil
		w.interactiveEventInitPackets(policy, at.AddDate(0, 0, 1))
		w.interactiveEventInitPackets(policy, at.AddDate(0, 0, 2))
		now := at.AddDate(0, 0, 2)
		var st persistedEventUIState
		if _, err := s.Database().Get(eventUIStateTable, eventUIStateKey(w.account), &st); err != nil || st.Ev512Pickaxes != 4 {
			t.Fatalf("week %d pickaxe facts: %+v / %v", week, st, err)
		}
		if week == 0 {
			for _, cmd := range []uint16{protocol.CmdEventAction, protocol.CmdEventQuery} {
				arg := []uint32{0, 1} // Can't skip to the spectrometer row first.
				if cmd == protocol.CmdEventQuery {
					arg[1] = 0
				}
				p, err := w.handleEventCommand(ctx, cmd, makeEventCMD(512, arg...), now)
				if err != nil || len(p) == 0 || p[0].Payload[0] != 0 {
					t.Fatalf("out-of-order or query produced a mining payout: %+v, %v", p, err)
				}
			}
		}
		for j := range 4 {
			node := nodes[used]
			used++
			p, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(512, node[0], node[1]), now.Add(time.Duration(j)*time.Second))
			if err != nil || len(p) < 2 || p[0].Name == "event_512_not_ready" {
				t.Fatalf("source mining node %v: %+v / %v", node, p, err)
			}
		}
	}
	when := start.AddDate(0, 0, 16).Add(time.Minute)
	if mining := w.welcomeMiningMailScope(); mining != nil {
		mail, err := s.ListLegacyPreviewMailbox(ctx, storage.LegacyPreviewMailbox{
			Account: w.account, Role: w.role.ID, Source: w.role.ConfigVersion, Mining: mining,
		}, when)
		if err != nil || len(mail) != 10 {
			t.Fatalf("expected ten pending mining rewards before 513 admission: %+v %v", mail, err)
		}
		out, err := w.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxOpen, nil, when)
		if err != nil || len(out) != 2 || out[0].ID != protocol.NotiMailboxList || out[0].Payload[0] != 10 {
			t.Fatalf("failed native mining inbox open: %+v %v", out, err)
		}
		req := binary.LittleEndian.AppendUint32(nil, uint32(len(mail)))
		for _, m := range mail {
			req = binary.LittleEndian.AppendUint64(req, m.ID)
		}
		req = binary.LittleEndian.AppendUint16(req, 0)
		out, err = w.handleLegacyPreviewMailbox(ctx, protocol.CmdMailboxAttachments, req, when)
		if err != nil || len(out) != 2 || out[0].ID != 14 || out[1].ID != protocol.CmdMailboxAttachments {
			t.Fatalf("failed native mining attachment collection: %+v %v", out, err)
		}
	}
	b, err := inventory.ReadBag(w.role.State)
	if err != nil {
		t.Fatal(err)
	}
	item, err := w.spacetimeTicket(b)
	slots := lootService.BagRules.Slots["[material]"]
	if err != nil || item.Template != catalog.SpacetimeTicketAccount || item.Amount != 30 ||
		item.Slot < slots[0] || item.Slot > slots[1] {
		t.Fatalf("original mining nodes did not supply the two material-bag payouts: %+v / %v", item, err)
	}
	before := bytes.Clone(w.role.State)
	for _, active := range []bool{true, false} {
		policy.Extra.SeriaWelcomeEnabled = active
		setPolicy()
		p, err := w.handleEventCommand(ctx, protocol.CmdEventAction, makeEventCMD(512, 2, 1), when)
		if err != nil || len(p) == 0 || p[0].Payload[0] != 0 || !bytes.Equal(w.role.State, before) {
			t.Fatal("closed or already claimed mining node granted tickets again")
		}
	}
}

func TestSpacetimeWelcomeWeeklyBoxContainsRealSourceTicket(t *testing.T) {
	const box = 50061510
	s, svc, role := setupBoosterTestStore(t, []inventory.BagItem{{Slot: 65, Template: box, Amount: 1}})
	got, _, _, _, _, applied, err := openBoosterBox(context.Background(), s, nil, svc, role.AccountID, role,
		[]byte("owned-source-welcome-weekly"), cmd160Plain(65, 1, 0), nil)
	if err != nil || !applied {
		t.Fatalf("owned Welcome weekly box could not open: %v", err)
	}
	b, err := inventory.ReadBag(got.State)
	if err != nil {
		t.Fatal(err)
	}
	want := map[uint32]uint32{50061519: 1, 50081872: 45, 50081870: 400, catalog.SpacetimeTicketAccount: 10}
	slots := svc.BagRules.Slots["[material]"]
	for _, item := range b.Items {
		if want[item.Template] != item.Amount || (item.Template == catalog.SpacetimeTicketAccount &&
			(item.Slot < slots[0] || item.Slot > slots[1])) {
			t.Fatalf("wrong native weekly reward: %+v", item)
		}
		delete(want, item.Template)
	}
	if len(want) != 0 {
		t.Fatalf("source box dropped a reward row: %+v", want)
	}
}

func TestSpacetimeWelcomeWeeklyHistoryToOriginalBoxes(t *testing.T) {
	root := os.Getenv("US100_TEST_LEGACY_COMBINED_PREVIEW")
	if root == "" {
		t.Skip("paired historical Newbie box archive required")
	}
	src := filepath.Join(filepath.Dir(root), "spacetime-weekly-welcome-r20", "01-50061510.stk")
	original, err := os.ReadFile(src + ".bin")
	if err != nil {
		t.Fatal(err)
	}
	stk := catalog.ScriptRecord{Path: "stackable/50061001/50061510.stk",
		SHA256: fmt.Sprintf("%x", sha256.Sum256(original))}
	raw, err := os.ReadFile(src + ".tokens.json")
	if err != nil || json.Unmarshal(raw, &stk.Cells) != nil {
		t.Fatalf("missing original Newbie box export: %v", err)
	}
	store, svc, role := setupBoosterTestStore(t, nil)
	ctx := context.Background()
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", "50", map[string]any{
			"id": 50, "account_id": role.AccountID, "wire_id": 2, "profession": role.Profession,
			"config_version": role.ConfigVersion, "state": role.State,
		})
	}); err != nil {
		t.Fatal(err)
	}
	peer, err := store.LiveCharacter(role.AccountID, 50)
	if err != nil {
		t.Fatal(err)
	}
	date := func(month time.Month, day, h int) time.Time { return time.Date(2022, month, day, h, 0, 0, 0, time.UTC) }
	// These are isolated input cutoffs, not asserted maintenance-hour
	// discoveries. The grant still respects the original STK expiry.
	window := events.NewbieWeeklyWindow{AfterMarch22: date(time.March, 22, 11), BeforeApril19: date(time.April, 19, 6),
		EarnFrom: date(time.April, 19, 13), EarnUntil: date(time.May, 31, 9)}
	now := date(time.May, 9, 16)
	facts := events.NewbieWeeklyFacts{Account: role.AccountID, CoveredFrom: window.AfterMarch22, CoveredThrough: date(time.May, 10, 10), Complete: true,
		Logins: []time.Time{date(time.May, 6, 10), date(time.May, 6, 11), date(time.May, 7, 10), date(time.May, 8, 10)}}
	for i := range 29 {
		facts.Clears = append(facts.Clears, events.NewbieWeeklyClear{Run: fmt.Sprintf("replayed-%02d", i),
			At: date(time.May, 8, 10).Add(time.Duration(i) * time.Minute), Optimal: true})
	}
	facts.Clears = append(facts.Clears, facts.Clears[0],
		events.NewbieWeeklyClear{Run: "not-optimal", At: date(time.May, 8, 12)},
		events.NewbieWeeklyClear{Run: "prior-week", At: date(time.May, 3, 8), Optimal: true})
	grant := func(c storage.Character, item catalog.LootItem) (json.RawMessage, error) {
		bag, err := inventory.ReadBag(c.State)
		if err != nil {
			return nil, err
		}
		bag, _, err = bag.Add(catalog.LootCatalog{Source: svc.Catalog.Source, Items: map[uint32]catalog.LootItem{item.ID: item}},
			svc.BagRules, item.ID, 1)
		if err != nil {
			return nil, err
		}
		return inventory.SaveBag(c.State, bag)
	}
	issue := func(c storage.Character, f events.NewbieWeeklyFacts, at time.Time, goal storage.SpacetimeNewbieWeeklyGoal,
		grant func(storage.Character, catalog.LootItem) (json.RawMessage, error)) (storage.Character, bool, error) {
		return store.PrepareSpacetimeNewbieWeeklyBox(ctx, c.AccountID, c.ID, c.ConfigVersion, window, f, at, goal, stk, grant)
	}
	reject := func(f events.NewbieWeeklyFacts, at time.Time, goal storage.SpacetimeNewbieWeeklyGoal) {
		t.Helper()
		rev := store.Database().Revision()
		if _, made, err := issue(role, f, at, goal, grant); made || err == nil || rev != store.Database().Revision() {
			t.Fatal("unverified historical record granted a weekly box")
		}
	}
	missing := facts
	missing.Complete = false
	reject(missing, now, storage.SpacetimeNewbieLogins)
	missing = facts
	missing.CoveredFrom = window.AfterMarch22.Add(time.Minute)
	reject(missing, now, storage.SpacetimeNewbieLogins)
	missing = facts
	missing.Account++
	reject(missing, now, storage.SpacetimeNewbieLogins)
	veteran := facts
	veteran.Logins = append(append([]time.Time(nil), facts.Logins...), window.AfterMarch22.Add(time.Hour))
	reject(veteran, now, storage.SpacetimeNewbieLogins)
	reject(facts, now, storage.SpacetimeNewbieClears)
	reject(facts, date(time.May, 10, 9), storage.SpacetimeNewbieLogins)
	reject(facts, date(time.May, 31, 9), storage.SpacetimeNewbieLogins)
	facts.Clears = append(facts.Clears, events.NewbieWeeklyClear{Run: "thirtieth", At: date(time.May, 9, 11), Optimal: true})
	if _, made, err := issue(role, facts, now, storage.SpacetimeNewbieLogins, func(storage.Character, catalog.LootItem) (json.RawMessage, error) {
		return nil, errors.New("no output slot")
	}); made || err == nil {
		t.Fatal("failed box placement consumed the entitlement")
	}
	for _, goal := range []storage.SpacetimeNewbieWeeklyGoal{storage.SpacetimeNewbieLogins, storage.SpacetimeNewbieClears} {
		next, made, err := issue(role, facts, now, goal, grant)
		if !made || err != nil || next.ID != role.ID {
			t.Fatalf("qualified historic box was not granted: %v", err)
		}
		role = next
		if _, made, err := issue(peer, facts, now, goal, grant); made || err != nil {
			t.Fatalf("weekly completion replay paid another character: %v", err)
		}
	}
	bag, err := inventory.ReadBag(role.State)
	if err != nil || len(bag.Items) != 1 || bag.Items[0].Template != catalog.SpacetimeNewbieWeeklyBox || bag.Items[0].Amount != 2 {
		t.Fatalf("expected exactly the two original boxes: %+v %v", bag.Items, err)
	}
	for i := byte(0); i < 2; i++ {
		var done bool
		role, _, _, _, _, done, err = openBoosterBox(ctx, store, nil, svc, role.AccountID, role,
			[]byte{'W', '3', i}, cmd160Plain(bag.Items[0].Slot, 1, 0), nil)
		if !done || err != nil {
			t.Fatalf("source box from historical replay did not open: %v", err)
		}
	}
	bag, err = inventory.ReadBag(role.State)
	want := map[uint32]uint32{50061519: 2, 50081872: 90, 50081870: 800, catalog.SpacetimeTicketAccount: 20}
	for _, it := range bag.Items {
		if want[it.Template] != it.Amount {
			t.Fatalf("unexpected source reward: %+v", it)
		}
		delete(want, it.Template)
	}
	if err != nil || len(want) != 0 {
		t.Fatalf("missing source award: %+v %v", want, err)
	}
}
