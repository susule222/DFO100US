package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"math"
	"math/rand"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/inventory"
	"dfolan/internal/storage"
	"dfolan/internal/world"
)

func TestTownAICompleteLoadoutAllProfessionsInsigniaTalismansAndTitles(t *testing.T) {
	cat := loadAILoadoutCatalog()
	if cat == nil {
		t.Fatal("embedded ai_loadout_catalog.json.gz failed to load")
	}

	rng := rand.New(rand.NewSource(20261217))
	badTitles := make(map[uint32]bool)
	for id := uint32(500330545); id <= 500330554; id++ {
		badTitles[id] = true
	}
	for id := uint32(501330000); id <= 501330030; id++ {
		badTitles[id] = true
	}

	// Verify all 16 professions x multiple spawns at Lv 95..100 cover complete 11 avatar slots,
	// job-matched weapon/armor/insignia/gems/talismans/runes, clean titles, and Mode 1 / Mode 3 wire serialization.
	mgr := newTownAIManager(nil, catalog.Characters{}, 98765)
	mgr.SetChannelContext([2]byte{1, 10})

	for prof := byte(0); prof <= 15; prof++ {
		adv := byte(1)
		if prof == 9 || prof == 10 {
			adv = 0
		}
		if prof == 0 || prof == 3 || prof == 11 {
			adv = 5
		}
		basicEq, worn, runes, fame := buildCompleteAILoadout(prof, adv, 100, rng)
		if fame == 0 {
			t.Fatalf("prof %d adv %d produced zero fame", prof, adv)
		}

		wornBySlot := make(map[uint16]protocol.ActorWornUS224, len(worn))
		for _, w := range worn {
			wornBySlot[w.Slot] = w
		}

		// 1. All 11 avatar slots 0..10 must be populated (no empty Hat/Face/Torso/Skin/Aura/WeaponAvatar).
		for s := uint16(0); s <= 10; s++ {
			w, ok := wornBySlot[s]
			if !ok || !w.Avatar || w.Template == 0 {
				t.Fatalf("prof %d missing avatar slot %d: %+v", prof, s, w)
			}
			if w.CloneTemplate != 0 {
				t.Fatalf("prof %d avatar slot %d unexpectedly has CloneTemplate=%d", prof, s, w.CloneTemplate)
			}
		}

		// 2. Weapon (12), Armor (14..18), Accessories (19..21), Special (22, 23, 25) all filled at Lv.100.
		for _, s := range []uint16{12, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 25} {
			if w, ok := wornBySlot[s]; !ok || w.Template == 0 || w.Avatar {
				t.Fatalf("prof %d missing combat slot %d: %+v", prof, s, w)
			}
		}

		// 3. Clean title check (slot 13 if worn).
		if titleW, ok := wornBySlot[13]; ok {
			if badTitles[titleW.Template] {
				t.Fatalf("prof %d equipped broken giant title %d", prof, titleW.Template)
			}
		}

		// 4. Guild Insignia (31) + 4 FlagGems.
		ins, ok := wornBySlot[31]
		if !ok || ins.Template == 0 {
			t.Fatalf("prof %d missing Guild Insignia (slot 31)", prof)
		}
		encodedGems, hasGems := protocol.EncodeFlagGems(ins.FlagGems)
		if !hasGems {
			t.Fatalf("prof %d FlagGems invalid: %+v", prof, ins.FlagGems)
		}
		for gi, gid := range ins.FlagGems {
			if gid < 90000 {
				t.Fatalf("prof %d FlagGems[%d]=%d empty/invalid", prof, gi, gid)
			}
		}

		// 5. Talismans (33..35) + 9 matching Runes.
		for _, ts := range []uint16{33, 34, 35} {
			tw, ok := wornBySlot[ts]
			if !ok || tw.Template == 0 {
				t.Fatalf("prof %d adv %d missing talisman slot %d", prof, adv, ts)
			}
			for ri, rc := range tw.RuneSockets {
				if rc < 1 || rc > 5 {
					t.Fatalf("prof %d talisman %d socket %d invalid color %d", prof, ts, ri, rc)
				}
			}
		}
		if len(runes) != 9 {
			t.Fatalf("prof %d adv %d equipped runes=%d, want 9", prof, adv, len(runes))
		}

		// 6. Wire serialization check: NOTI 2 Mode 1 & Mode 3 carry both encoded FlagGems and 9-rune vector.
		ai := &townAIPlayer{
			ActorID:       uint16(20100 + int(prof)),
			Name:          "TestHero",
			Profession:    prof,
			Advancement:   adv,
			Awakening:     3,
			Level:         100,
			Fame:          fame,
			Equipment:     basicEq,
			Worn:          worn,
			EquippedRunes: runes,
		}
		m1, err := mgr.AdditionPacket(ai, [2]byte{1, 10})
		if err != nil {
			t.Fatalf("prof %d AdditionPacket: %v", prof, err)
		}
		m3, err := mgr.InspectMode3Packet(ai, [2]byte{1, 10})
		if err != nil {
			t.Fatalf("prof %d InspectMode3Packet: %v", prof, err)
		}
		var wantRunes [1 + 9*4]byte
		wantRunes[0] = 9
		for i := 0; i < 9; i++ {
			binary.LittleEndian.PutUint32(wantRunes[1+i*4:], runes[i])
		}
		for label, pkt := range map[string]outboundPacket{"mode1": m1, "mode3": m3} {
			if !bytes.Contains(pkt.Payload, encodedGems[:]) {
				t.Fatalf("prof %d %s missing encoded FlagGems", prof, label)
			}
			if !bytes.Contains(pkt.Payload, wantRunes[:]) {
				t.Fatalf("prof %d %s missing 9-rune wire vector", prof, label)
			}
		}
	}

	// Verify both Set and Mix modes occur naturally for avatars & armor across spawns.
	avatarSetByID := make(map[string]map[uint16]uint32)
	for _, s := range cat.Avatars["11"].Sets {
		_ = s
	}
	_ = avatarSetByID
	armorSetCount := 0
	armorMixCount := 0
	for i := 0; i < 60; i++ {
		_, worn, _, _ := buildCompleteAILoadout(11, 1, 100, rng) // Swordman F Weapon Master -> larmor
		coats := uint32(0)
		pants := uint32(0)
		for _, w := range worn {
			if w.Slot == 14 {
				coats = w.Template
			} else if w.Slot == 16 {
				pants = w.Template
			}
		}
		matchedSet := false
		for _, s := range cat.ArmorSets["larmor"] {
			if s.Slots["14"].ID == coats && s.Slots["16"].ID == pants {
				matchedSet = true
				break
			}
		}
		if matchedSet {
			armorSetCount++
		} else {
			armorMixCount++
		}
	}
	if armorSetCount == 0 || armorMixCount == 0 {
		t.Fatalf("expected both armor Set and Mix loadouts across spawns, got set=%d mix=%d", armorSetCount, armorMixCount)
	}
}

func TestTownAIGridAStarConcaveCornerAvoidanceAndEscape(t *testing.T) {
	// U-shaped corridor where direct straight line crosses void [250..450, 120..260]
	uWalkable := [][4]int32{
		{50, 120, 200, 240},  // left pillar
		{50, 260, 600, 100},  // bottom bridge (y=[260..360])
		{450, 120, 200, 240}, // right pillar
	}
	grid := buildTownNavGrid(uWalkable)
	if grid == nil {
		t.Fatal("buildTownNavGrid returned nil")
	}

	path := planWalkablePathWithGrid(grid, uWalkable, 140, 150, 560, 150, nil)
	if len(path) < 2 {
		t.Fatalf("expected multi-waypoint detour around U-void, got %+v", path)
	}
	prevX, prevY := int32(140), int32(150)
	maxY := uint16(0)
	for i, wp := range path {
		if !segmentInsideWalkable(uWalkable, prevX, prevY, int32(wp[0]), int32(wp[1])) {
			t.Fatalf("A* U-shape leg %d (%d,%d)->(%d,%d) clipped outside walkable!", i, prevX, prevY, wp[0], wp[1])
		}
		if wp[1] > maxY {
			maxY = wp[1]
		}
		prevX, prevY = int32(wp[0]), int32(wp[1])
	}
	if maxY < 260 {
		t.Fatalf("expected path to traverse bottom bridge (y>=260), maxY=%d path=%+v", maxY, path)
	}

	// Verify corner-adjacent stuck position finds an interior escape point away from the wall edge.
	escX, escY, ok := findInteriorEscapePoint(grid, uWalkable, 54, 124)
	if !ok {
		t.Fatal("expected findInteriorEscapePoint to succeed for corner-hugging coordinate")
	}
	if math.Hypot(float64(escX)-54, float64(escY)-124) < 15 || !pointInWalkableWithMargin(uWalkable, int32(escX), int32(escY), 10, 7) {
		t.Fatalf("escape point (%d,%d) too close to corner or lacks margin", escX, escY)
	}
}

func TestTownAICrossMapPortalExitAndEntrance(t *testing.T) {
	conf := filepath.Join("..", "..", "configs", "us100")
	worldCat, err := catalog.LoadWorld(filepath.Join(conf, "world.generated.json"))
	if err != nil {
		t.Fatalf("load world: %v", err)
	}

	// Locate a real connected non-Seria area pair in worldCat.
	var srcArea catalog.WorldArea
	var crossPOI townAreaPOI
	for _, a := range worldCat.Areas {
		if len(a.Walkable) == 0 || isSeriaWorldArea(a) || len(a.Portals) == 0 {
			continue
		}
		pois := extractAreaPOIsWithCatalog(a, &worldCat)
		for _, p := range pois {
			if p.Kind == 2 && p.CanCrossMap {
				srcArea = a
				crossPOI = p
				break
			}
		}
		if crossPOI.CanCrossMap {
			break
		}
	}
	if !crossPOI.CanCrossMap {
		t.Fatal("expected at least one connected cross-map portal in world.generated.json")
	}

	mgr := newTownAIManager(nil, catalog.Characters{}, 424242)
	mgr.SetChannelContext([2]byte{1, 10})
	mgr.SetAreaPOIs(srcArea.Town, srcArea.Area, []townAreaPOI{crossPOI})

	cfg := events.TownAIPolicy{
		Enabled:          true,
		AreaPopulation:   4,
		MovementEnabled:  true,
		MaxMovingPerTick: 4,
		MinLevel:         50,
		MaxLevel:         100,
	}
	pop := mgr.EnsureAreaPopulationWithConfig(srcArea.Town, srcArea.Area, crossPOI.PortalX, crossPOI.PortalY, srcArea.Walkable, false, nil, cfg)
	if len(pop) != 4 {
		t.Fatalf("pop=%d want 4", len(pop))
	}

	// 1. Cross-map exit: steer pop[0] from ~45px inside the portal's own walkable rect to PortalX, PortalY.
	traveler := pop[0]
	portalCopy := crossPOI
	pRectIdx, _, _ := nearestWalkableRectIndex(srcArea.Walkable, int32(crossPOI.PortalX), int32(crossPOI.PortalY))
	pRect := srcArea.Walkable[pRectIdx]
	midX := pRect[0] + pRect[2]/2
	startX := int32(crossPOI.PortalX) + 45
	if midX < int32(crossPOI.PortalX) {
		startX = int32(crossPOI.PortalX) - 45
	}
	traveler.X, traveler.Y = clampPointToWalkable(srcArea.Walkable, startX, int32(crossPOI.PortalY), nil)
	traveler.TargetX = crossPOI.PortalX
	traveler.TargetY = crossPOI.PortalY
	traveler.Behavior = aiBehaviorCrossMap
	traveler.TargetPortal = &portalCopy
	traveler.Moving = false
	traveler.NextMoveAt = 0
	traveler.PauseUntil = 0

	now := time.Now().Add(time.Minute)
	mgr.nextArrivalMs = now.Add(time.Hour).UnixMilli() // hold Pass 3 so Pass 1/2 are isolated first

	var sawLeaveNoti23 bool
	for step := 0; step < 30 && !sawLeaveNoti23; step++ {
		pkts := mgr.TickMovementWithPlayer(srcArea.Town, srcArea.Area, srcArea.Walkable, false, nil, true, 1500, 300, now.Add(time.Duration(step)*300*time.Millisecond), cfg)
		for _, pkt := range pkts {
			if pkt.ID == 23 && len(pkt.Payload) >= 10 {
				actor := binary.LittleEndian.Uint16(pkt.Payload[0:2])
				dt := binary.LittleEndian.Uint32(pkt.Payload[2:6])
				da := binary.LittleEndian.Uint32(pkt.Payload[6:10])
				if actor == traveler.ActorID && dt == crossPOI.DestTown && da == crossPOI.DestArea {
					sawLeaveNoti23 = true
				}
			}
		}
	}
	if !sawLeaveNoti23 {
		t.Fatalf("expected traveler %d to emit NOTI 23 transition to %d/%d", traveler.ActorID, crossPOI.DestTown, crossPOI.DestArea)
	}
	if traveler.Town != crossPOI.DestTown || traveler.Area != crossPOI.DestArea {
		t.Fatalf("traveler area=%d/%d, want %d/%d", traveler.Town, traveler.Area, crossPOI.DestTown, crossPOI.DestArea)
	}

	// 2. Cross-map entrance: advance clock so Pass 3 pulls the traveler (or newcomer) back into srcArea through the portal!
	later := now.Add(25 * time.Second)
	mgr.nextArrivalMs = 0
	for _, ai := range mgr.areaRoster[aiAreaKey(crossPOI.DestTown, crossPOI.DestArea)] {
		ai.LastCrossMapMs = 0
	}
	enterPkts := mgr.TickMovementWithPlayer(srcArea.Town, srcArea.Area, srcArea.Walkable, false, nil, true, 1500, 300, later, cfg)
	var sawBasic, sawAdd, sawEnterNoti23, sawMove bool
	for _, pkt := range enterPkts {
		switch pkt.Name {
		case "town_ai_enter_basic":
			sawBasic = true
		case "town_ai_addition":
			sawAdd = true
		case "town_ai_enter_area":
			if pkt.ID == 23 && binary.LittleEndian.Uint32(pkt.Payload[2:6]) == srcArea.Town && binary.LittleEndian.Uint32(pkt.Payload[6:10]) == srcArea.Area {
				sawEnterNoti23 = true
			}
		case "town_ai_user_move":
			sawMove = true
		}
	}
	if !sawBasic || !sawAdd || !sawEnterNoti23 || !sawMove {
		t.Fatalf("expected NOTI 2 Mode 0 + Mode 1 + NOTI 23 + NOTI 22 on portal entrance, got basic=%v add=%v noti23=%v move=%v", sawBasic, sawAdd, sawEnterNoti23, sawMove)
	}
}

func TestAILoadoutCatalogExcludesBrokenPartSetAvatars(t *testing.T) {
	cat := loadAILoadoutCatalog()
	if cat == nil {
		t.Fatal("embedded ai_loadout_catalog.json.gz failed to load")
	}

	// Known crashing avatar template IDs referencing missing [part set index] 10209 / 10210 in etc/equipmentpartset.etc.
	forbidden := map[uint32]bool{
		115550620: true,
		115560523: true,
		115570487: true,
		115500576: true,
		115510512: true,
		115540534: true,
		115520531: true,
		115530505: true,
		114530608: true,
		114530614: true,
	}

	for prof := 0; prof <= 15; prof++ {
		pKey := strconv.Itoa(prof)
		av, ok := cat.Avatars[pKey]
		if !ok {
			t.Fatalf("prof %d missing from cat.Avatars", prof)
		}
		if len(av.Sets) < 20 {
			t.Fatalf("prof %d has only %d avatar sets, want >= 20", prof, len(av.Sets))
		}
		for setIdx, slotMap := range av.Sets {
			if len(slotMap) < 8 {
				t.Fatalf("prof %d set %d has only %d slots, want >= 8", prof, setIdx, len(slotMap))
			}
			for slotKey, tmplID := range slotMap {
				if forbidden[tmplID] {
					t.Fatalf("prof %d set %d slot %s contains broken partset avatar %d", prof, setIdx, slotKey, tmplID)
				}
			}
		}
		for slot := 0; slot <= 10; slot++ {
			sKey := strconv.Itoa(slot)
			pool := av.Singles[sKey]
			if len(pool) == 0 {
				t.Fatalf("prof %d avatar single slot %s is empty", prof, sKey)
			}
			for _, tmplID := range pool {
				if forbidden[tmplID] {
					t.Fatalf("prof %d single slot %s contains broken partset avatar %d", prof, sKey, tmplID)
				}
			}
		}
	}
}

func clampInt32(v, lo, hi int32) int32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func TestTownAIDelayNextArrivalSuppressesImmediatePass3Entrance(t *testing.T) {
	worldCat, err := catalog.LoadWorld(filepath.Join("..", "..", "configs", "us100", "world.generated.json"))
	if err != nil {
		t.Fatalf("load world: %v", err)
	}
	var srcArea catalog.WorldArea
	var crossPOI townAreaPOI
	for _, a := range worldCat.Areas {
		if isSeriaWorldArea(a) || len(a.Walkable) == 0 {
			continue
		}
		for _, p := range extractAreaPOIsWithCatalog(a, &worldCat) {
			if p.Kind == 2 && p.CanCrossMap && (p.DestTown != a.Town || p.DestArea != a.Area) {
				srcArea = a
				crossPOI = p
				break
			}
		}
		if crossPOI.CanCrossMap {
			break
		}
	}
	if !crossPOI.CanCrossMap {
		t.Fatal("failed to find area with cross-map portal")
	}

	mgr := newTownAIManager(nil, catalog.Characters{}, 13579)
	mgr.SetAreaPOIs(srcArea.Town, srcArea.Area, extractAreaPOIsWithCatalog(srcArea, &worldCat))
	cfg := events.DefaultAIPolicy().Town
	cfg.Enabled = true
	cfg.AreaPopulation = 4
	cfg.MovementEnabled = true
	cfg.MaxMovingPerTick = 4

	popCfg := cfg
	popCfg.AreaPopulation = 3
	pop := mgr.EnsureAreaPopulationWithConfig(srcArea.Town, srcArea.Area, 300, 220, srcArea.Walkable, false, nil, popCfg)
	if len(pop) == 0 {
		t.Fatal("expected initial area population")
	}
	for _, ai := range pop {
		ai.NextMoveAt = 1 << 60
		ai.PauseUntil = 1 << 60
	}

	// Simulate transition settle delay: even though nextArrivalMs was 0, DelayNextArrival blocks Pass 3.
	now := time.Now()
	mgr.DelayNextArrival(now.Add(4 * time.Second).UnixMilli())

	earlyPkts := mgr.TickMovementWithPlayer(srcArea.Town, srcArea.Area, srcArea.Walkable, false, nil, true, 500, 240, now.Add(1*time.Second), cfg)
	for _, pkt := range earlyPkts {
		if pkt.Name == "town_ai_enter_basic" || pkt.Name == "town_ai_enter_area" {
			t.Fatalf("Pass-3 newcomer arrived before DelayNextArrival expired: %+v", pkt)
		}
	}

	// Once past the delay window, Pass 3 can admit a newcomer through the portal.
	laterPkts := mgr.TickMovementWithPlayer(srcArea.Town, srcArea.Area, srcArea.Walkable, false, nil, true, 500, 240, now.Add(5*time.Second), cfg)
	var sawBasic, sawAdd, sawArea bool
	for _, pkt := range laterPkts {
		switch pkt.Name {
		case "town_ai_enter_basic":
			sawBasic = true
		case "town_ai_addition":
			sawAdd = true
		case "town_ai_enter_area":
			if pkt.ID == 23 {
				sawArea = true
			}
		}
	}
	if !sawBasic || !sawAdd || !sawArea {
		t.Fatalf("expected Pass-3 newcomer after DelayNextArrival expired, got basic=%v add=%v area=%v", sawBasic, sawAdd, sawArea)
	}
}

func TestWorldHandleCMD36PausesTownAITickerUntilTransitionCompletes(t *testing.T) {
	conf := filepath.Join("..", "..", "configs", "us100")
	worldCat, err := catalog.LoadWorld(filepath.Join(conf, "world.generated.json"))
	if err != nil {
		t.Fatalf("load world: %v", err)
	}
	charsCat, err := catalog.LoadCharacters(filepath.Join(conf, "characters.generated.json"))
	if err != nil {
		t.Fatalf("load characters: %v", err)
	}

	// Find two deterministically sorted, un-gated connected areas so CMD 36 transition succeeds.
	var keys []string
	for k := range worldCat.Areas {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var srcArea, dstArea catalog.WorldArea
	for _, k := range keys {
		a := worldCat.Areas[k]
		if isSeriaWorldArea(a) || len(a.Walkable) == 0 || len(a.Pending) > 0 || a.MinimumLevel > 70 {
			continue
		}
		for _, p := range a.Portals {
			if dest, ok := worldCat.Areas[catalog.AreaKey(p.Town, p.Area)]; ok &&
				!isSeriaWorldArea(dest) && len(dest.Walkable) > 0 && len(dest.Pending) == 0 && dest.MinimumLevel <= 70 {
				srcArea = a
				dstArea = dest
				break
			}
		}
		if len(dstArea.Walkable) > 0 {
			break
		}
	}
	if len(dstArea.Walkable) == 0 {
		t.Fatal("failed to find valid portal-connected areas")
	}

	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "test.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	acc, err := store.DevelopmentAccount(ctx, "cmd36-transition-tester")
	if err != nil {
		t.Fatal(err)
	}
	stJSON, err := inventory.SaveBag(json.RawMessage(`{"level":70}`), inventory.Bag{Version: "ordinary-bag-v1"})
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acc,
		Name:          "Walker",
		ConfigVersion: worldCat.Source.Checksum,
		State:         stJSON,
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	role.WireID = 101

	worldSvc := &world.Service{Store: store, Catalog: worldCat}
	w := &worldSession{
		service:     worldSvc,
		account:     acc,
		flags:       [3]byte{0, 1, 1},
		professions: charsCat,
		characters:  &character.Service{Store: store, Catalog: charsCat},
		channelCtx:  [2]byte{1, 10},
		level:       70,
	}
	srcX := uint16(srcArea.Walkable[0][0] + 20)
	srcY := uint16(srcArea.Walkable[0][1] + 20)
	if err := w.enter(role, storage.WorldPosition{Town: srcArea.Town, Area: srcArea.Area, X: srcX, Y: srcY}); err != nil {
		t.Fatal(err)
	}
	savedSrc, err := store.SaveWorld(ctx, acc, role.ID, w.state, storage.WorldPosition{Town: srcArea.Town, Area: srcArea.Area, X: srcX, Y: srcY})
	if err != nil {
		t.Fatal(err)
	}
	w.state = savedSrc
	w.setTownAIView(true, srcArea.Town, srcArea.Area)

	dstX := uint16(dstArea.Walkable[0][0] + 20)
	dstY := uint16(dstArea.Walkable[0][1] + 20)
	cmd36 := make([]byte, 21)
	binary.LittleEndian.PutUint32(cmd36[0:4], dstArea.Town)
	binary.LittleEndian.PutUint32(cmd36[4:8], dstArea.Area)
	binary.LittleEndian.PutUint16(cmd36[8:10], dstX)
	binary.LittleEndian.PutUint16(cmd36[10:12], dstY)
	cmd36[12] = 0
	binary.LittleEndian.PutUint32(cmd36[13:17], srcArea.Town)
	binary.LittleEndian.PutUint16(cmd36[17:19], uint16(srcArea.Area))

	type sentFrame struct {
		kind byte
		id   uint16
	}
	var frames []sentFrame
	var sawTickDuringTransition bool
	var noti24Order, ack36Order, noti23Order = -1, -1, -1
	send := func(kind byte, id uint16, payload []byte) error {
		frames = append(frames, sentFrame{kind: kind, id: id})
		if kind == 1 && id == 36 {
			ack36Order = len(frames)
		}
		if kind == 0 && id == 23 {
			noti23Order = len(frames)
		}
		if kind == 0 && id == 24 {
			noti24Order = len(frames)
		}
		// Simulate background ticker running concurrently during every write in the transition sequence.
		if tickPkts := w.tickTownAIMovement(time.Now()); len(tickPkts) > 0 {
			sawTickDuringTransition = true
		}
		return nil
	}
	event := func(map[string]any) {}

	if err := w.handle(36, cmd36, send, event); err != nil {
		t.Fatalf("handle CMD 36 failed: %v", err)
	}
	if sawTickDuringTransition {
		t.Fatal("background Town AI ticker emitted packets mid-transition before NOTI 24 completed")
	}
	if ack36Order < 0 || noti23Order <= ack36Order || noti24Order <= noti23Order {
		t.Fatalf("unexpected CMD 36 packet ordering: ack36=%d noti23=%d noti24=%d frames=%+v", ack36Order, noti23Order, noti24Order, frames)
	}

	st := w.aiState()
	st.mu.Lock()
	activeAfter := st.viewActive
	viewTown := st.viewTown
	viewArea := st.viewArea
	nextArrivalMs := st.townAI.nextArrivalMs
	if st.townAI != nil {
		for _, ai := range st.townAI.areaRoster[aiAreaKey(dstArea.Town, dstArea.Area)] {
			ai.NextMoveAt = 1 << 60
			ai.PauseUntil = 1 << 60
		}
	}
	st.mu.Unlock()
	if !activeAfter || viewTown != dstArea.Town || viewArea != dstArea.Area {
		t.Fatalf("expected Town AI view re-enabled on %d/%d after CMD 36, got active=%v town=%d area=%d", dstArea.Town, dstArea.Area, activeAfter, viewTown, viewArea)
	}
	if nextArrivalMs <= time.Now().UnixMilli() {
		t.Fatalf("expected Pass-3 arrival delay after CMD 36, got nextArrivalMs=%d", nextArrivalMs)
	}

	earlyTick := w.tickTownAIMovement(time.Now().Add(500 * time.Millisecond))
	for _, pkt := range earlyTick {
		if pkt.Name == "town_ai_enter_basic" || pkt.Name == "town_ai_enter_area" {
			t.Fatalf("unexpected Pass-3 newcomer immediately after CMD 36 transition: %+v", pkt)
		}
	}
}

func TestAILoadoutCatalogExcludesRedXBrokenAurasAndAvatars(t *testing.T) {
	cat := loadAILoadoutCatalog()
	if cat == nil {
		t.Fatal("embedded ai_loadout_catalog.json.gz failed to load")
	}

	banned := map[uint32]string{
		401590114: "aura missing NPK sprite",
		501590054: "dragon soul aura missing .ani",
		501590055: "blood dragon soul aura empty visual",
		502590001: "dragon soul aura missing .ani",
		502590002: "blood dragon soul aura empty visual",
		503590001: "dragon soul aura missing .ani",
		503590002: "blood dragon soul aura empty visual",
		504590001: "dragon soul aura missing .ani",
		504590002: "blood dragon soul aura empty visual",
		505590001: "dragon soul aura missing .ani",
		505590002: "blood dragon soul aura empty visual",
		506590001: "dragon soul aura missing .ani",
		506590002: "blood dragon soul aura empty visual",
		507590001: "dragon soul aura missing .ani",
		507590002: "blood dragon soul aura empty visual",
		508590001: "dragon soul aura missing .ani",
		508590002: "blood dragon soul aura empty visual",
		509590001: "dragon soul aura missing .ani",
		509590002: "blood dragon soul aura empty visual",
		512590001: "dragon soul aura missing .ani",
		512590002: "blood dragon soul aura empty visual",
		513590001: "dragon soul aura missing .ani",
		513590002: "blood dragon soul aura empty visual",
		514590002: "dragon soul aura missing .ani",
		514590003: "blood dragon soul aura empty visual",
		515590001: "dragon soul aura missing .ani",
		515590002: "blood dragon soul aura empty visual",
		57559:     "male priest belt missing NPK sprite",
		57560:     "male priest belt missing NPK sprite",
	}

	for prof := 0; prof <= 15; prof++ {
		key := strconv.Itoa(prof)
		avProf, ok := cat.Avatars[key]
		if !ok {
			t.Fatalf("missing avatars entry for prof %s", key)
		}
		if len(avProf.Singles["9"]) < 15 {
			t.Fatalf("prof %s aura singles count=%d, want >= 15", key, len(avProf.Singles["9"]))
		}
		for setIdx, sm := range avProf.Sets {
			for slot, iid := range sm {
				if reason, bad := banned[iid]; bad {
					t.Fatalf("prof %s set[%d] slot %s contains banned item %d (%s)", key, setIdx, slot, iid, reason)
				}
			}
		}
		for slot, ids := range avProf.Singles {
			for _, iid := range ids {
				if reason, bad := banned[iid]; bad {
					t.Fatalf("prof %s single slot %s contains banned item %d (%s)", key, slot, iid, reason)
				}
			}
		}
	}
}

func TestSpawnRandomAIExcludesCreator(t *testing.T) {
	mgr := newTownAIManager(nil, catalog.Characters{}, 123456)
	seen := map[byte]int{}
	for i := 0; i < 200; i++ {
		ai := mgr.spawnRandomAIWithLevelRange(1, 0, 100, 100, 80, 100)
		if ai.Profession == 10 {
			t.Fatalf("spawn %d unexpectedly picked Creator (profession 10)", i)
		}
		seen[ai.Profession]++
	}
	if len(seen) < 12 {
		t.Fatalf("expected broad coverage across playable professions, got %d: %v", len(seen), seen)
	}
}

func TestTownAIFullEnhancementsRealStatsFameAndLevelSync(t *testing.T) {
	cfg := filepath.Join("..", "..", "configs", "us100")
	charsCat, err := catalog.LoadCharacters(filepath.Join(cfg, "characters.generated.json"))
	if err != nil {
		t.Fatalf("load characters catalog: %v", err)
	}
	lootCat, err := catalog.LoadLoot(filepath.Join(cfg, "loot.generated.json"))
	if err != nil {
		t.Fatalf("load loot catalog: %v", err)
	}
	eqCat, err := inventory.LoadEquipmentCatalog(filepath.Join(cfg, "equipment.generated.json"), lootCat.Source.Checksum)
	if err != nil {
		t.Fatalf("load equipment catalog: %v", err)
	}

	rng := rand.New(rand.NewSource(20261227))
	mgr := newTownAIManager(eqCat, charsCat, 20261227)
	mgr.SetChannelContext([2]byte{1, 10})

	// 1. Check fixed-damage physical subclass (M.Slayer Berserker: prof=0, adv=3 -> phys_indep, STR=3).
	_, wornB, runesB, _ := buildCompleteAILoadout(0, 3, 100, rng)
	bySlotB := map[uint16]protocol.ActorWornUS224{}
	for _, w := range wornB {
		bySlotB[w.Slot] = w
	}
	if wep := bySlotB[12]; wep.SeparateUpgrade < 7 {
		t.Fatalf("expected Berserker Lv.100 weapon SeparateUpgrade >= 7, got %d", wep.SeparateUpgrade)
	} else if wep.EnchantCard == 0 {
		t.Fatalf("expected Berserker weapon EnchantCard > 0")
	}
	ampCount := 0
	for _, sl := range []uint16{14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 25} {
		w, ok := bySlotB[sl]
		if !ok {
			t.Fatalf("missing combat slot %d", sl)
		}
		if w.EnchantCard == 0 {
			t.Fatalf("missing EnchantCard on slot %d", sl)
		}
		if w.AmplifyType != 0 {
			if w.AmplifyType != 3 || w.AmplifyValue == 0 {
				t.Fatalf("Berserker slot %d unexpected amplify type=%d val=%d (want type=3, val>0)", sl, w.AmplifyType, w.AmplifyValue)
			}
			ampCount++
		}
	}
	if ampCount == 0 {
		t.Fatalf("expected amplified pieces on Lv.100 Berserker")
	}
	// Check avatars carry socketed emblems.
	emblemFilled := 0
	for sl := uint16(0); sl <= 9; sl++ {
		if bySlotB[sl].EmblemSockets.HasAny() {
			for _, es := range bySlotB[sl].EmblemSockets {
				if es.Emblem != 0 {
					emblemFilled++
				}
			}
		}
	}
	if emblemFilled < 8 {
		t.Fatalf("expected >= 8 socketed avatar emblems at Lv.100, got %d", emblemFilled)
	}
	// Check Creature (26) + Artifacts (27..29).
	for _, sl := range []uint16{26, 27, 28, 29} {
		if bySlotB[sl].Template == 0 {
			t.Fatalf("missing creature/artifact slot %d", sl)
		}
	}

	// 2. Check buffer SPR subclass (M.Priest Crusader: prof=4, adv=1 -> buf_spr, SPR=2).
	_, wornC, _, _ := buildCompleteAILoadout(4, 1, 100, nil)
	for _, w := range wornC {
		if w.Slot >= 14 && w.Slot <= 25 && w.Slot != 24 && w.AmplifyType != 0 && w.AmplifyType != 2 {
			t.Fatalf("Crusader slot %d unexpected amplify type=%d (want 2=SPR)", w.Slot, w.AmplifyType)
		}
	}

	// 3. Check real fame parity & real .chr base stats + SlotExpansionMask.
	realFame := computeAIAdventurerFame(eqCat, wornB, runesB, 100)
	if realFame == 0 {
		t.Fatal("computeAIAdventurerFame returned 0 for Lv.100 loadout")
	}
	ai := mgr.spawnRandomAIWithLevelRange(1, 0, 100, 100, 96, 96)
	wantFame := computeAIAdventurerFame(eqCat, ai.Worn, ai.EquippedRunes, ai.Level)
	if ai.Fame != wantFame {
		t.Fatalf("spawned AI fame=%d != real BagAdventurerFameAtLevel=%d", ai.Fame, wantFame)
	}
	block, blob := mgr.aiInspectData(ai)
	if block.SlotExpansionMask != 0x13 {
		t.Fatalf("Lv.96 AI SlotExpansionMask=%#x want=0x13", block.SlotExpansionMask)
	}
	prof := charsCat.Professions[ai.Profession]
	wantHP := uint32(math.Round((float64(prof.InitialAttributes["[hp max]"]) + 95*float64(prof.BaseGrowth["[hp max]"])) * 10))
	gotHP := binary.LittleEndian.Uint32(blob[0:4])
	if gotHP != wantHP {
		t.Fatalf("Lv.96 prof=%d HP wire=%d want real .chr growth=%d", ai.Profession, gotHP, wantHP)
	}

	// 4. Verify syncAIPartyLevelPackets rebuilds loadout & emits BOTH Basic + Addition when level shifts >8.
	w := &worldSession{
		level:      100,
		channelCtx: [2]byte{1, 10},
		ai:         &worldAIState{townAI: mgr},
	}
	lowAI := mgr.spawnRandomAIWithLevelRange(1, 0, 100, 100, 30, 30)
	w.ai.party = []uint16{lowAI.ActorID}
	pkts := w.syncAIPartyLevelPackets()
	if len(pkts) != 2 || pkts[0].Name != "town_ai_level_synced" || pkts[1].Name != "town_ai_addition" {
		t.Fatalf("expected [town_ai_level_synced, town_ai_addition], got %+v", pkts)
	}
	if lowAI.Level != 100 {
		t.Fatalf("expected AI level synced to 100, got %d", lowAI.Level)
	}
	hasEarring := false
	for _, eq := range lowAI.Worn {
		if eq.Slot == 25 {
			hasEarring = true
		}
	}
	if !hasEarring {
		t.Fatal("expected rebuilt Lv.100 AI loadout to include Earring (slot 25)")
	}
}

func TestTownAILv100FameTiersAndMagicSealUnsealed(t *testing.T) {
	conf := filepath.Join("..", "..", "configs", "us100")
	lootCat, err := catalog.LoadLoot(filepath.Join(conf, "loot.generated.json"))
	if err != nil {
		t.Fatalf("load loot: %v", err)
	}
	eqCat, err := inventory.LoadEquipmentCatalog(filepath.Join(conf, "equipment.generated.json"), lootCat.Source.Checksum)
	if err != nil {
		t.Fatalf("load equipment: %v", err)
	}
	charsCat, err := catalog.LoadCharacters(filepath.Join(conf, "characters.generated.json"))
	if err != nil {
		t.Fatalf("load characters: %v", err)
	}
	msCat := loadMagicSealCatalog()
	mgr := newTownAIManager(eqCat, charsCat, 20261231)

	mythicSet := make(map[uint32]bool)
	for _, pool := range aiMythicCoatsByArmor {
		for _, id := range pool {
			mythicSet[id] = true
		}
	}
	for _, id := range aiMythicWrists {
		mythicSet[id] = true
	}
	for _, id := range aiMythicEarrings {
		mythicSet[id] = true
	}

	const nLv100 = 200
	over10k := 0
	over12k5 := 0
	var minFame, maxFame uint32
	for i := 0; i < nLv100; i++ {
		ai := mgr.spawnRandomAIWithLevelRange(1, 0, 100, 100, 100, 100)
		if i == 0 || ai.Fame < minFame {
			minFame = ai.Fame
		}
		if ai.Fame > maxFame {
			maxFame = ai.Fame
		}
		if ai.Fame >= 10000 {
			over10k++
		}
		if ai.Fame >= 12500 {
			over12k5++
		}
		mythics := 0
		for _, w := range ai.Worn {
			if mythicSet[w.Template] {
				mythics++
			}
			if _, isMS := msCat.lookupItem(w.Template); isMS && (w.MagicSeal == nil || len(w.MagicSeal.Options) == 0) {
				t.Fatalf("Lv.100 AI %s worn slot %d tmpl %d missing unsealed MagicSeal", ai.Name, w.Slot, w.Template)
			}
		}
		if mythics > 1 {
			t.Fatalf("Lv.100 AI %s equipped %d mythics (want <= 1)", ai.Name, mythics)
		}
	}
	t.Logf("Lv.100 AI fame (%d samples): min=%d max=%d >=10000: %d/%d >=12500: %d/%d", nLv100, minFame, maxFame, over10k, nLv100, over12k5, nLv100)
	if over10k*100 < nLv100*95 {
		t.Fatalf("expected >=95%% Lv.100 AIs >=10000 fame, got %d/%d (min=%d max=%d)", over10k, nLv100, minFame, maxFame)
	}
	if over12k5*100 < nLv100*50 {
		t.Fatalf("expected >=50%% Lv.100 AIs >=12500 fame, got %d/%d (min=%d max=%d)", over12k5, nLv100, minFame, maxFame)
	}
	if maxFame < 14500 {
		t.Fatalf("expected top Lv.100 AI fame >=14500, got %d", maxFame)
	}

	// Verify Lv.40..90 AIs unseal every Magic Seal item (zero '?' icons).
	sealedChecked := 0
	for i := 0; i < 100; i++ {
		ai := mgr.spawnRandomAIWithLevelRange(1, 0, 100, 100, 40, 90)
		for _, w := range ai.Worn {
			if _, isMS := msCat.lookupItem(w.Template); isMS {
				sealedChecked++
				if w.MagicSeal == nil || len(w.MagicSeal.Options) == 0 {
					t.Fatalf("Lv.%d AI %s worn slot %d tmpl %d missing unsealed MagicSeal", ai.Level, ai.Name, w.Slot, w.Template)
				}
			}
		}
	}
	t.Logf("MagicSeal auto-unsealed verified on %d worn items across 100 Lv.40..90 AIs", sealedChecked)
}

func TestTownAISkillTreesAndLinglongEmblems(t *testing.T) {
	conf := filepath.Join("..", "..", "configs", "us100")
	lootCat, err := catalog.LoadLoot(filepath.Join(conf, "loot.generated.json"))
	if err != nil {
		t.Fatalf("load loot: %v", err)
	}
	eqCat, err := inventory.LoadEquipmentCatalog(filepath.Join(conf, "equipment.generated.json"), lootCat.Source.Checksum)
	if err != nil {
		t.Fatalf("load equipment: %v", err)
	}
	charsCat, err := catalog.LoadCharacters(filepath.Join(conf, "characters.generated.json"))
	if err != nil {
		t.Fatalf("load characters: %v", err)
	}
	learning, err := character.LoadLearningCatalog(filepath.Join(conf, "skills.generated.json"), lootCat.Source.Checksum)
	if err != nil {
		t.Fatalf("load skills: %v", err)
	}

	mgr := newTownAIManager(eqCat, charsCat, 20261231)
	mgr.SetLearningCatalog(learning)

	cases := []struct {
		label         string
		prof, adv     byte
		wantMastery   uint16
		forbidMastery []uint16
	}{
		{"ElemBomber", 8, 1, 36, nil},
		{"WeaponMaster", 0, 1, 94, nil},
		{"SwordMaster", 11, 1, 22, nil},
		{"Seraph", 14, 1, 18, []uint16{84, 85}},
		{"DarkKnight", 9, 0, 0, nil},
	}
	for _, tc := range cases {
		trees := learning.BuildAISkillTrees(tc.prof, tc.adv, 3, 100)
		if len(trees[0]) == 0 || len(trees[1]) == 0 {
			t.Fatalf("%s returned empty skill tree: %d / %d", tc.label, len(trees[0]), len(trees[1]))
		}
		have := make(map[uint16]byte, len(trees[0]))
		for _, sk := range trees[0] {
			have[sk.ID] = sk.Level
		}
		if tc.wantMastery != 0 && have[tc.wantMastery] == 0 {
			t.Fatalf("%s missing own armor mastery skill %d (tree len=%d)", tc.label, tc.wantMastery, len(trees[0]))
		}
		for _, fid := range tc.forbidMastery {
			if have[fid] != 0 {
				t.Fatalf("%s unexpectedly included foreign armor mastery %d", tc.label, fid)
			}
		}
		basicEq, worn, runes, fame := buildCompleteAILoadout(tc.prof, tc.adv, 100, nil)
		if realFame := computeAIAdventurerFame(eqCat, worn, runes, 100); realFame > 0 {
			fame = realFame
		}
		ai := &townAIPlayer{
			ActorID:       20200 + uint16(tc.prof),
			Name:          tc.label,
			Profession:    tc.prof,
			Advancement:   tc.adv,
			Awakening:     3,
			Level:         100,
			Fame:          fame,
			Equipment:     basicEq,
			Worn:          worn,
			EquippedRunes: runes,
		}
		m1, err := mgr.AdditionPacket(ai, [2]byte{1, 10})
		if err != nil {
			t.Fatalf("%s AdditionPacket: %v", tc.label, err)
		}
		m3, err := mgr.InspectMode3Packet(ai, [2]byte{1, 10})
		if err != nil {
			t.Fatalf("%s InspectMode3Packet: %v", tc.label, err)
		}
		if len(m1.Payload) < 200 || len(m3.Payload) < 200 {
			t.Fatalf("%s serialized inspect packets unexpectedly short: m1=%d m3=%d", tc.label, len(m1.Payload), len(m3.Payload))
		}
		// Verify Linglong emblem present on Lv.100 avatars and Fame >= 10000.
		sawLinglong := false
		for _, w := range worn {
			if w.Avatar {
				for _, soc := range w.EmblemSockets {
					if soc.Emblem >= 490706338 && soc.Emblem <= 490706369 {
						sawLinglong = true
					}
				}
			}
		}
		if !sawLinglong {
			t.Fatalf("%s Lv.100 loadout did not equip any Linglong emblem", tc.label)
		}
		if fame < 10000 {
			t.Fatalf("%s Lv.100 fame=%d want >=10000", tc.label, fame)
		}
		t.Logf("%s: skills=%d mastery=%d(lv=%d) fame=%d m1=%dB m3=%dB", tc.label, len(trees[0]), tc.wantMastery, have[tc.wantMastery], fame, len(m1.Payload), len(m3.Payload))
	}

	// Verify M.Crusader (job=4, adv=1) keeps party-buffer skills and excludes Holy Ghost Mace (sid=258).
	mcTrees := learning.BuildAISkillTrees(4, 1, 3, 100)
	mcHave := make(map[uint16]byte, len(mcTrees[0]))
	for _, sk := range mcTrees[0] {
		mcHave[sk.ID] = sk.Level
	}
	if mcHave[258] != 0 {
		t.Fatalf("MCrusader unexpectedly included Holy Ghost Mace (sid=258) at lv=%d", mcHave[258])
	}
	for _, want := range []uint16{19, 20, 21, 22, 23, 45} {
		if mcHave[want] == 0 {
			t.Fatalf("MCrusader missing party buff skill %d (tree len=%d)", want, len(mcTrees[0]))
		}
	}
}
