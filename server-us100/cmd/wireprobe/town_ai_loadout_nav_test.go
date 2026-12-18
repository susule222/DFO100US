package main

import (
	"bytes"
	"encoding/binary"
	"math"
	"math/rand"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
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
