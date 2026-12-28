package world

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/db100"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
)

func TestTransitionAuthority(t *testing.T) {
	s := Service{Catalog: catalog.WorldCatalog{Areas: map[string]catalog.WorldArea{
		"38/0": {Town: 38, Area: 0, MinimumLevel: 1, Walkable: [][4]int32{{0, 0, 1000, 500}}, Portals: []catalog.Portal{{Bounds: [4]int32{500, 200, 80, 80}, Town: 38, Area: 1}, {Town: 38, Area: 3}}},
		"38/1": {Town: 38, Area: 1, MinimumLevel: 1, Walkable: [][4]int32{{400, 100, 250, 300}}, SeriaReturnWarp: true, ReturnWarpBounds: [][4]int32{{470, 320, 150, 40}}},
		"38/3": {Town: 38, Area: 3, MinimumLevel: 14, Walkable: [][4]int32{{0, 0, 1000, 500}}},
	}}, Rules: Rules{RequirePortalProximity: true, PortalMargin: 10}}
	old := storage.WorldPosition{Town: 38, Area: 0, X: 550, Y: 230}
	req := protocol.AreaChangeRequest{Town: 38, Area: 1, X: 544, Y: 311, PreviousTown: 38, PreviousArea: 0}
	next, e := s.Transition(1, old, req)
	if e != nil || next.Return == nil {
		t.Fatalf("valid entry: %+v %v", next, e)
	}
	req.Area = 3
	if _, e = s.Transition(1, old, req); !errors.Is(e, ErrLevel) {
		t.Fatal("level gate bypass", e)
	}
	req.Area = 1
	req.X = 65535
	if _, e = s.Transition(1, old, req); e == nil {
		t.Fatal("outside coordinates accepted")
	}
	req.X = 544
	req.PreviousTown = 39
	if _, e = s.Transition(1, old, req); e == nil {
		t.Fatal("stale origin accepted")
	}
	req.PreviousTown = 38
	old.X = 10
	if _, e = s.Transition(1, old, req); e == nil {
		t.Fatal("remote portal bypass")
	}
	next.X = 550
	next.Y = 340
	back := protocol.AreaChangeRequest{Town: 38, Area: 0, X: 561, Y: 234, PreviousTown: 38, PreviousArea: 1}
	returned, e := s.Transition(1, next, back)
	if e != nil || returned.Return != nil {
		t.Fatalf("return warp: %+v %v", returned, e)
	}
	back.Area = 3
	if _, e = s.Transition(20, next, back); e == nil {
		t.Fatal("return warp arbitrary destination")
	}
}

func TestSourceSeriaRoundTrip(t *testing.T) {
	cat, e := catalog.LoadWorld("../../configs/world.generated.json")
	if e != nil {
		t.Fatal(e)
	}
	s := Service{Catalog: cat, Rules: Rules{RequirePortalProximity: true, PortalMargin: 10}}
	start := storage.WorldPosition{Town: 38, Area: 0, X: 622, Y: 196}
	inside, e := s.Transition(1, start, protocol.AreaChangeRequest{Town: 38, Area: 1, X: 544, Y: 311, PreviousTown: 38, PreviousArea: 0})
	if e != nil {
		t.Fatal(e)
	}
	inside.Y = 340
	// Captured map-selector request supplies a non-walkable generic landing
	// point. Only an authorized Seria return resolves to the saved origin.
	out, e := s.Transition(1, inside, protocol.AreaChangeRequest{Town: 38, Area: 0, X: 746, Y: 157, PreviousTown: 38, PreviousArea: 1})
	if e != nil || out.Return != nil || out.Town != start.Town || out.Area != start.Area {
		t.Fatalf("source return warp failed: %+v %v", out, e)
	}
	if out.X != start.X || out.Y != start.Y {
		t.Fatal("saved return coordinates lost", out)
	}
	inside.Return.X = 65535
	if _, e = s.Transition(1, inside, protocol.AreaChangeRequest{Town: 38, Area: 0, X: 561, Y: 234, PreviousTown: 38, PreviousArea: 1}); e == nil {
		t.Fatal("invalid saved origin accepted")
	}
}

func TestSeriaRoomEntryMapsEveryTownToItsSeriaRoom(t *testing.T) {
	cat, e := catalog.LoadWorld("../../configs/us100/world.generated.json")
	if e != nil {
		t.Fatal(e)
	}
	s := Service{Catalog: cat, Rules: Rules{RequirePortalProximity: false, PortalMargin: 32}}
	fallback := storage.WorldPosition{Town: 38, Area: 0, X: 561, Y: 234}

	// 1. Elvengard street (38/0) -> Elvengard Seria's Room (38/1) with Return to 38/0.
	p, changed := s.SeriaRoomEntry(1, storage.WorldPosition{Town: 38, Area: 0, X: 561, Y: 234}, fallback)
	if !changed || p.Town != 38 || p.Area != 1 || p.Return == nil || p.Return.Town != 38 || p.Return.Area != 0 {
		t.Fatalf("38/0 -> Seria failed: changed=%v pos=%+v", changed, p)
	}
	if !Walkable(cat.Areas["38/1"], p.X, p.Y) || inReturnWarpBounds(cat.Areas["38/1"], p.X, p.Y) {
		t.Fatalf("38/1 spawn invalid or inside warp: %+v", p)
	}

	// 2. Elvengard dungeon gate (38/2) -> Elvengard Seria's Room (38/1) with Return to 38/0 (Seria gate).
	p2, changed := s.SeriaRoomEntry(1, storage.WorldPosition{Town: 38, Area: 2, X: 410, Y: 236}, fallback)
	if !changed || p2.Town != 38 || p2.Area != 1 || p2.Return == nil || p2.Return.Town != 38 || p2.Return.Area != 0 {
		t.Fatalf("38/2 -> Seria failed: changed=%v pos=%+v", changed, p2)
	}

	// 3. Dedicated Seria-room town (Silver Crown 1/1 -> 1/0, Behemoth 4/1 -> 4/0, Beast Central Park 51/1 -> 51/0).
	for _, tc := range []struct {
		level    byte
		cur      storage.WorldPosition
		wantTown uint32
		wantArea uint32
	}{
		{10, storage.WorldPosition{Town: 1, Area: 1, X: 500, Y: 250}, 1, 0},
		{50, storage.WorldPosition{Town: 4, Area: 1, X: 500, Y: 250}, 4, 0},
		{100, storage.WorldPosition{Town: 51, Area: 1, X: 500, Y: 250}, 51, 0},
		{100, storage.WorldPosition{Town: 83, Area: 1, X: 500, Y: 250}, 83, 0},
		{100, storage.WorldPosition{Town: 98, Area: 1, X: 500, Y: 250}, 98, 0},
	} {
		got, ch := s.SeriaRoomEntry(tc.level, tc.cur, fallback)
		if !ch || got.Town != tc.wantTown || got.Area != tc.wantArea {
			t.Fatalf("town %d/%d -> got changed=%v %+v, want %d/%d", tc.cur.Town, tc.cur.Area, ch, got, tc.wantTown, tc.wantArea)
		}
		if err := s.ValidatePosition(tc.level, got); err != nil {
			t.Fatalf("town %d/%d Seria spawn failed validation: %v (%+v)", tc.wantTown, tc.wantArea, err, got)
		}
	}

	// 4. Town without dedicated Seria map (Death Valley 44/0) -> shared 38/1 with Return to 44/0,
	//    and walking out of 38/1 returns cleanly to 44/0.
	dv := storage.WorldPosition{Town: 44, Area: 0, X: 500, Y: 250}
	if err := s.ValidatePosition(50, dv); err != nil {
		t.Fatalf("44/0 baseline invalid: %v", err)
	}
	got, ch := s.SeriaRoomEntry(50, dv, fallback)
	if !ch || got.Town != 38 || got.Area != 1 || got.Return == nil || got.Return.Town != 44 || got.Return.Area != 0 {
		t.Fatalf("44/0 -> shared Seria failed: changed=%v %+v", ch, got)
	}
	out, err := s.Transition(50, got, protocol.AreaChangeRequest{Town: 44, Area: 0, X: 746, Y: 157, PreviousTown: 38, PreviousArea: 1})
	if err != nil || out.Town != 44 || out.Area != 0 || out.X != 500 || out.Y != 250 || out.Return != nil {
		t.Fatalf("exit shared Seria back to 44/0 failed: out=%+v err=%v", out, err)
	}
}

func TestEnterPersistsSeriaRoomSpawn(t *testing.T) {
	cat, e := catalog.LoadWorld("../../configs/us100/world.generated.json")
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "test.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	acctID, err := store.DevelopmentAccount(ctx, "seria-test")
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{AccountID: acctID, Name: "Tester", ConfigVersion: cat.Source.Checksum, State: []byte(`{"level":100}`)}, 12)
	if err != nil {
		t.Fatal(err)
	}
	svc := Service{Store: store, Catalog: cat, Rules: Rules{RequirePortalProximity: false, PortalMargin: 32}}
	spawn := storage.WorldPosition{Town: 38, Area: 0, X: 561, Y: 234}

	// First town entry -> lands in 38/1 (Elvengard Seria's Room) with Return to 38/0.
	st, err := svc.Enter(ctx, acctID, role.ID, 100, spawn)
	if err != nil {
		t.Fatal(err)
	}
	if st.Position.Town != 38 || st.Position.Area != 1 || st.Position.Return == nil || st.Position.Return.Town != 38 || st.Position.Return.Area != 0 {
		t.Fatalf("first Enter did not spawn in Seria's Room: %+v", st.Position)
	}

	// Simulate character moving out into Beast Central Park 51/1, then re-entering town -> lands in 51/0!
	park := storage.WorldPosition{Town: 51, Area: 1, X: 500, Y: 250}
	if _, err := store.SaveWorld(ctx, acctID, role.ID, st, park); err != nil {
		t.Fatal(err)
	}
	st2, err := svc.Enter(ctx, acctID, role.ID, 100, spawn)
	if err != nil {
		t.Fatal(err)
	}
	if st2.Position.Town != 51 || st2.Position.Area != 0 {
		t.Fatalf("re-entry from 51/1 should land in 51/0 Seria's Room, got %+v", st2.Position)
	}
}

func TestElvengardToHendonMyreAndWestCoastTransitions(t *testing.T) {
	cat, err := catalog.LoadWorld("../../configs/us100/world.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "town_nav.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	acctID, err := store.DevelopmentAccount(ctx, "nav-test")
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "Walker",
		ConfigVersion: cat.Source.Checksum,
		State:         []byte(`{"level":19}`),
	}, 12)
	if err != nil {
		t.Fatal(err)
	}
	svc := Service{Store: store, Catalog: cat, Rules: Rules{RequirePortalProximity: true, PortalMargin: 64}}
	owner := QuestAccess{Account: acctID, Character: role.ID}

	// 1. Elvengard 38/0 -> 38/3 with landing coordinate inside 38/3's return portal [207,134,120,40]
	//    just above 38/3's walkable [207,165,120,30] must succeed and clamp to walkable.
	from38 := storage.WorldPosition{Town: 38, Area: 0, X: 1393, Y: 364}
	to383, err := svc.Transition(19, from38, protocol.AreaChangeRequest{
		Town: 38, Area: 3, X: 267, Y: 154, PreviousTown: 38, PreviousArea: 0,
	}, owner)
	if err != nil {
		t.Fatalf("38/0 -> 38/3 transition failed: %v", err)
	}
	if to383.Town != 38 || to383.Area != 3 || !Walkable(cat.Areas["38/3"], to383.X, to383.Y) {
		t.Fatalf("38/3 clamped position invalid: %+v", to383)
	}

	// 2. Recovered portals after [quest condition] in Hendon Myre 39/0 must include
	//    West Coast (40/0), Elvengard (38/3), and animated Seria's Room door (38/1).
	hm := cat.Areas["39/0"]
	for _, want := range [][2]uint32{{40, 0}, {38, 3}, {38, 1}} {
		if !areaHasPortalTo(hm, want[0], want[1]) {
			t.Fatalf("Hendon Myre 39/0 missing recovered portal to %d/%d", want[0], want[1])
		}
	}
	// 3. Elvengard 38/0 must also recover walkable rectangles after [quest condition] (e.g. [571,172,210,80]).
	if !Walkable(cat.Areas["38/0"], 650, 180) {
		t.Fatalf("Elvengard 38/0 missing recovered walkable rectangle around (650,180)")
	}
}

func TestSeriaRoomWarpGateTransitions(t *testing.T) {
	cat, err := catalog.LoadWorld("../../configs/us100/world.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "seria_warp.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	acctID, err := store.DevelopmentAccount(ctx, "seria-warp-test")
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "Warper",
		ConfigVersion: cat.Source.Checksum,
		State:         []byte(`{"level":19}`),
	}, 12)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AcceptQuest(ctx, acctID, role.ID, 3156, cat.Source.Checksum, 1, 100, nil, 0, "test-model"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CommitQuestReward(ctx, acctID, role.ID, 3156, cat.Source.Checksum, "test-model", "test-reward", func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
		return cur.State, json.RawMessage(`{}`), nil
	}); err != nil {
		t.Fatal(err)
	}
	owner := QuestAccess{Account: acctID, Character: role.ID}
	svc := Service{Store: store, Catalog: cat, Rules: Rules{RequirePortalProximity: true, PortalMargin: 32}}

	seriaGatePos := storage.WorldPosition{
		Town:   38,
		Area:   1,
		X:      950,
		Y:      240,
		Return: &storage.WorldReturn{Town: 38, Area: 0, X: 561, Y: 234},
	}

	// 1. All captured Seria's Room Warp Gate (Flag=5) destinations succeed and clear Return.
	for _, tc := range []struct {
		name string
		town uint32
		area uint32
		x, y uint16
	}{
		{"elvenmere", 38, 7, 467, 286},
		{"hendon_training_center", 39, 0, 1768, 263},
		{"hendon_back_alley", 39, 2, 377, 278},
		{"elvengard", 38, 0, 561, 234},
	} {
		got, err := svc.Transition(19, seriaGatePos, protocol.AreaChangeRequest{
			Town:         tc.town,
			Area:         tc.area,
			X:            tc.x,
			Y:            tc.y,
			Flag:         protocol.AreaChangeFlagSeriaWarp,
			PreviousTown: 38,
			PreviousArea: 1,
			TailFlags:    [2]byte{protocol.AreaChangeFlagSeriaWarp, 0},
		}, owner)
		if err != nil {
			t.Fatalf("%s warp failed: %v", tc.name, err)
		}
		if got.Town != tc.town || got.Area != tc.area || got.Return != nil {
			t.Fatalf("%s warp unexpected pos: %+v", tc.name, got)
		}
		if !Walkable(cat.Areas[catalog.AreaKey(tc.town, tc.area)], got.X, got.Y) {
			t.Fatalf("%s warp landed outside walkable: %+v", tc.name, got)
		}
	}

	// Live capture regression: character standing at the entry door (38/1, Return=39/0)
	// uses the Warp Gate ("传送阵") to teleport to 38/0 (艾尔文防线), which sends TailFlags[0]=6.
	liveSvc := svc
	liveSvc.Rules.RequirePortalProximity = false // configs/world-probe.json live policy
	doorPos := storage.WorldPosition{Town: 38, Area: 1, X: 544, Y: 311, Return: &storage.WorldReturn{Town: 39, Area: 0, X: 631, Y: 267}}
	gotSameTown, err := liveSvc.Transition(48, doorPos, protocol.AreaChangeRequest{
		Town:         38,
		Area:         0,
		X:            599,
		Y:            251,
		Flag:         protocol.AreaChangeFlagSeriaWarp,
		PreviousTown: 38,
		PreviousArea: 1,
		TailFlags:    [2]byte{protocol.AreaChangeTailSeriaWarpSameTown, 0},
	}, owner)
	if err != nil {
		t.Fatalf("same-town warp from door failed: %v", err)
	}
	if gotSameTown.Town != 38 || gotSameTown.Area != 0 || gotSameTown.Return != nil {
		t.Fatalf("same-town warp unexpected pos: %+v", gotSameTown)
	}
	if !Walkable(cat.Areas[catalog.AreaKey(38, 0)], gotSameTown.X, gotSameTown.Y) {
		t.Fatalf("same-town warp landed outside walkable: %+v", gotSameTown)
	}

	// 2. Level requirement still enforced on Warp Gate (Lv.1 cannot warp to Lv.17 Elvenmere).
	if _, err := svc.Transition(1, seriaGatePos, protocol.AreaChangeRequest{
		Town: 38, Area: 7, X: 467, Y: 286, Flag: protocol.AreaChangeFlagSeriaWarp, PreviousTown: 38, PreviousArea: 1,
	}, owner); !errors.Is(err, ErrLevel) {
		t.Fatalf("expected ErrLevel for Lv.1 warp to 38/7, got %v", err)
	}

	// 3. Proximity enforced when RequirePortalProximity=true (far-left side of Seria's Room rejected).
	farLeft := seriaGatePos
	farLeft.X, farLeft.Y = 220, 260
	if _, err := svc.Transition(19, farLeft, protocol.AreaChangeRequest{
		Town: 38, Area: 7, X: 467, Y: 286, Flag: protocol.AreaChangeFlagSeriaWarp, PreviousTown: 38, PreviousArea: 1,
	}, owner); err == nil {
		t.Fatal("expected proximity refusal from far-left of Seria's Room")
	}

	// 4. Flag=5 outside Seria's Room (e.g. Elvengard street 38/0) must NOT bypass portal adjacency.
	street := storage.WorldPosition{Town: 38, Area: 0, X: 561, Y: 234}
	if _, err := svc.Transition(19, street, protocol.AreaChangeRequest{
		Town: 39, Area: 2, X: 377, Y: 278, Flag: protocol.AreaChangeFlagSeriaWarp, PreviousTown: 38, PreviousArea: 0,
	}, owner); err == nil {
		t.Fatal("expected refusal for Flag=5 warp outside Seria's Room")
	}

	// 5. Even when old.Return happens to be in the same town/area (e.g. 39/0 at X=100) and
	//    RequirePortalProximity=false, Flag=5 must land at the Warp Gate destination (1768,263),
	//    not snap back to old.Return's coordinates.
	noProx := Service{Store: store, Catalog: cat, Rules: Rules{RequirePortalProximity: false, PortalMargin: 32}}
	sameTownRet := storage.WorldPosition{
		Town: 38, Area: 1, X: 545, Y: 290,
		Return: &storage.WorldReturn{Town: 39, Area: 0, X: 100, Y: 250},
	}
	gotSame, err := noProx.Transition(19, sameTownRet, protocol.AreaChangeRequest{
		Town: 39, Area: 0, X: 1768, Y: 263, Flag: protocol.AreaChangeFlagSeriaWarp, PreviousTown: 38, PreviousArea: 1,
	}, owner)
	if err != nil || gotSame.X != 1768 || gotSame.Y != 263 || gotSame.Return != nil {
		t.Fatalf("Flag=5 same-town warp snapped to Return instead of destination: %+v err=%v", gotSame, err)
	}

	// 6. Dedicated Seria's Room with a normal exit portal (e.g. 51/0 -> 51/1) under
	//    RequirePortalProximity=false must still execute the Seria Warp Gate branch
	//    (clear Return + clamp landing coords onto walkable bounds).
	dedicatedSeria := storage.WorldPosition{
		Town: 51, Area: 0, X: 545, Y: 290,
		Return: &storage.WorldReturn{Town: 38, Area: 0, X: 561, Y: 234},
	}
	gotDedicated, err := noProx.Transition(100, dedicatedSeria, protocol.AreaChangeRequest{
		Town: 51, Area: 1, X: 10, Y: 10, Flag: protocol.AreaChangeFlagSeriaWarp, PreviousTown: 51, PreviousArea: 0,
	}, owner)
	if err != nil {
		t.Fatalf("dedicated Seria 51/0 -> 51/1 Flag=5 warp failed: %v", err)
	}
	if gotDedicated.Return != nil {
		t.Fatalf("dedicated Seria Flag=5 warp did not clear Return: %+v", gotDedicated.Return)
	}
	if !Walkable(cat.Areas["51/1"], gotDedicated.X, gotDedicated.Y) {
		t.Fatalf("dedicated Seria Flag=5 warp did not clamp onto walkable 51/1: %+v", gotDedicated)
	}
}

func TestSeriaReturnTownAndBottomExit(t *testing.T) {
	cat, err := catalog.LoadWorld("../../configs/us100/world.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "seria_bottom.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	acctID, err := store.DevelopmentAccount(ctx, "seria-bottom-test")
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "Returner",
		ConfigVersion: cat.Source.Checksum,
		State:         []byte(`{"level":30}`),
	}, 12)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AcceptQuest(ctx, acctID, role.ID, 3156, cat.Source.Checksum, 1, 100, nil, 0, "test-model"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CommitQuestReward(ctx, acctID, role.ID, 3156, cat.Source.Checksum, "test-model", "test-reward", func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
		return cur.State, json.RawMessage(`{}`), nil
	}); err != nil {
		t.Fatal(err)
	}
	owner := QuestAccess{Account: acctID, Character: role.ID}
	s := Service{Store: store, Catalog: cat, Rules: Rules{RequirePortalProximity: true, PortalMargin: 32}}

	// 1. Return town resolution inside 38/1 (shared Seria's Room) from West Coast 40/0.
	seriaFrom40 := storage.WorldPosition{
		Town:   38,
		Area:   1,
		X:      544,
		Y:      363,
		Return: &storage.WorldReturn{Town: 40, Area: 0, X: 541, Y: 174},
	}
	town, err := s.SeriaReturnTown(seriaFrom40)
	if err != nil || town != 40 {
		t.Fatalf("SeriaReturnTown(38/1 -> 40) got town=%d err=%v", town, err)
	}

	// 2. Client emits CMD 36 (Flag=5, TailFlags=[0,0]) after ACK 1418 when walking
	//    into 38/1's bottom ReturnWarpBounds [472, 323, 150, 40]. Must restore Return (40/0).
	out, err := s.Transition(30, seriaFrom40, protocol.AreaChangeRequest{
		Town:         40,
		Area:         0,
		X:            541,
		Y:            174,
		Flag:         protocol.AreaChangeFlagSeriaWarp,
		PreviousTown: 38,
		PreviousArea: 1,
	}, owner)
	if err != nil || out.Town != 40 || out.Area != 0 || out.X != 541 || out.Y != 174 || out.Return != nil {
		t.Fatalf("Seria bottom exit 38/1 -> 40/0 failed: out=%+v err=%v", out, err)
	}

	// 3. When saved Return was a non-gate area (40/7) and client return list exits to
	//    West Coast area 0 (40/0), CMD 36 (Flag=5, TailFlags=[0,0]) must succeed.
	seriaFrom40_7 := storage.WorldPosition{
		Town:   38,
		Area:   1,
		X:      544,
		Y:      311,
		Return: &storage.WorldReturn{Town: 40, Area: 7, X: 500, Y: 200},
	}
	out40_0, err := s.Transition(30, seriaFrom40_7, protocol.AreaChangeRequest{
		Town:         40,
		Area:         0,
		X:            541,
		Y:            174,
		Flag:         protocol.AreaChangeFlagSeriaWarp,
		PreviousTown: 38,
		PreviousArea: 1,
	}, owner)
	if err != nil || out40_0.Town != 40 || out40_0.Area != 0 || out40_0.Return != nil || !Walkable(cat.Areas["40/0"], out40_0.X, out40_0.Y) {
		t.Fatalf("Seria bottom exit 38/1 (from 40/7) -> 40/0 failed: out=%+v err=%v", out40_0, err)
	}

	// 4. SeriaReturnTown fails outside Seria's Room.
	if _, err := s.SeriaReturnTown(storage.WorldPosition{Town: 40, Area: 0, X: 541, Y: 180}); err == nil {
		t.Fatal("expected SeriaReturnTown error outside Seria's Room")
	}
}

func TestDungeonAndLifeTownTransitions(t *testing.T) {
	cat := catalog.WorldCatalog{
		Areas: map[string]catalog.WorldArea{
			"38/1": {
				Town: 38, Area: 1, Kind: "[gate]",
				MapPath:         "map/cataclysm/town/elvengard/new_seria_room.map",
				SeriaReturnWarp: true,
				Imports:         []string{"map/common/(r)gate_seria.map"},
				Walkable:        [][4]int32{{190, 216, 240, 130}, {468, 144, 155, 220}},
			},
			"136/0": {
				Town: 136, Area: 0, Kind: "[normal]", MinimumLevel: 1,
				Walkable: [][4]int32{{80, 98, 2680, 470}},
			},
			"150/0": {
				Town: 150, Area: 0, Kind: "[normal]", MinimumLevel: 1,
				Walkable: [][4]int32{{11, 195, 1200, 580}},
			},
		},
	}
	svc := Service{Catalog: cat, Rules: Rules{RequirePortalProximity: true, PortalMargin: 120}}

	// Enter 136/0 from Ah-yi's position in Seria's Room (far from the right warp gate).
	seriaAyi := storage.WorldPosition{
		Town: 38, Area: 1, X: 225, Y: 225,
		Return: &storage.WorldReturn{Town: 38, Area: 0, X: 561, Y: 234},
	}
	inTown, err := svc.Transition(19, seriaAyi, protocol.AreaChangeRequest{
		Town: 136, Area: 0, X: 330, Y: 200, PreviousTown: 38, PreviousArea: 1,
	})
	if err != nil || inTown.Town != 136 || inTown.Area != 0 || inTown.X != 330 || inTown.Y != 200 {
		t.Fatalf("38/1 -> 136/0 failed: pos=%+v err=%v", inTown, err)
	}

	// Switch between 136/0 and 150/0.
	inLandmark, err := svc.Transition(19, inTown, protocol.AreaChangeRequest{
		Town: 150, Area: 0, X: 400, Y: 300, PreviousTown: 136, PreviousArea: 0,
	})
	if err != nil || inLandmark.Town != 150 || inLandmark.Area != 0 {
		t.Fatalf("136/0 -> 150/0 failed: pos=%+v err=%v", inLandmark, err)
	}

	// Return from 136/0 to Seria's Room (38/1) via Seria Gate portal preserves prior Seria return town (38/0).
	backSeria, err := svc.Transition(19, inTown, protocol.AreaChangeRequest{
		Town: 38, Area: 1, X: 561, Y: 234, PreviousTown: 136, PreviousArea: 0,
	})
	if err != nil || backSeria.Town != 38 || backSeria.Area != 1 || backSeria.Return == nil || backSeria.Return.Town != 38 || backSeria.Return.Area != 0 {
		t.Fatalf("136/0 -> 38/1 failed: pos=%+v err=%v", backSeria, err)
	}
}

func TestDockAndAirshipTeleportTransitions(t *testing.T) {
	cat, err := catalog.LoadWorld("../../configs/us100/world.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	wantDocks := []string{
		"6/3", "11/1", "17/1", "22/3", "31/1", "40/4", "40/6",
		"54/0", "54/1", "70/1", "76/0", "80/0", "92/0", "137/0", "139/0", "139/1",
	}
	for _, key := range wantDocks {
		a, ok := cat.Areas[key]
		if !ok {
			t.Fatalf("missing expected dock area %s", key)
		}
		if !hasTeleportOption(a, "dock") {
			t.Fatalf("area %s missing parsed dock teleport option: %+v", key, a.TeleportOptions)
		}
	}
	if !hasTeleportOption(cat.Areas["76/0"], "airship") {
		t.Fatalf("area 76/0 missing parsed airship teleport option: %+v", cat.Areas["76/0"].TeleportOptions)
	}

	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "dock_test.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	acctID, err := store.DevelopmentAccount(ctx, "dock-test")
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "Sailor",
		ConfigVersion: cat.Source.Checksum,
		State:         []byte(`{"level":65}`),
	}, 12)
	if err != nil {
		t.Fatal(err)
	}
	completeQuest := func(qid uint16) {
		t.Helper()
		if _, err := store.AcceptQuest(ctx, acctID, role.ID, qid, cat.Source.Checksum, 1, 100, nil, 0, "test-model"); err != nil {
			t.Fatal(err)
		}
		if _, err := store.CommitQuestReward(ctx, acctID, role.ID, qid, cat.Source.Checksum, "test-model", "test-reward", func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
			return cur.State, json.RawMessage(`{}`), nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	owner := QuestAccess{Account: acctID, Character: role.ID}

	proxSvc := Service{Store: store, Catalog: cat, Rules: Rules{RequirePortalProximity: true, PortalMargin: 32}}
	noProxSvc := Service{Store: store, Catalog: cat, Rules: Rules{RequirePortalProximity: false, PortalMargin: 32}}

	// Exact live captured transition: West Coast Port (40/4) -> Ghent Dock (6/3).
	src40_4 := storage.WorldPosition{Town: 40, Area: 4, X: 528, Y: 209}
	reqToGhent := protocol.AreaChangeRequest{
		Town: 6, Area: 3, X: 1668, Y: 213, Flag: protocol.AreaChangeFlagSeriaWarp,
		PreviousTown: 40, PreviousArea: 4,
	}

	// 1. Missing required quest 3515 for 6/3 must still be refused.
	if _, err := proxSvc.Transition(65, src40_4, reqToGhent, owner); err == nil {
		t.Fatal("expected quest 3515 refusal when entering 6/3 via dock")
	}

	completeQuest(3515)

	// 2. Level requirement for 6/3 (Lv.63) must still be enforced.
	if _, err := proxSvc.Transition(50, src40_4, reqToGhent, owner); !errors.Is(err, ErrLevel) {
		t.Fatalf("expected ErrLevel for Lv.50 dock travel to 6/3, got %v", err)
	}

	// 3. Valid dock travel succeeds under both RequirePortalProximity=true and false,
	//    clears Return, and does NOT report IsSeriaRightPortalWarp.
	for _, tc := range []struct {
		name string
		svc  Service
	}{
		{"proximity_on", proxSvc},
		{"proximity_off", noProxSvc},
	} {
		got, err := tc.svc.Transition(65, src40_4, reqToGhent, owner)
		if err != nil {
			t.Fatalf("%s: 40/4 -> 6/3 dock travel failed: %v", tc.name, err)
		}
		if got.Town != 6 || got.Area != 3 || got.X != 1668 || got.Y != 213 || got.Return != nil {
			t.Fatalf("%s: unexpected destination state: %+v", tc.name, got)
		}
		if tc.svc.IsSeriaRightPortalWarp(src40_4, reqToGhent) {
			t.Fatalf("%s: dock travel must not trigger IsSeriaRightPortalWarp", tc.name)
		}
	}

	// 4. Proximity check rejects dock warp when standing far from the dock trigger.
	farPos := storage.WorldPosition{Town: 40, Area: 4, X: 20, Y: 400}
	if _, err := proxSvc.Transition(65, farPos, reqToGhent, owner); err == nil {
		t.Fatal("expected proximity refusal when standing far from dock")
	}

	// 5. Non-dock destination (39/0) is refused from a dock-only area (40/4).
	if _, err := noProxSvc.Transition(65, src40_4, protocol.AreaChangeRequest{
		Town: 39, Area: 0, X: 500, Y: 250, Flag: protocol.AreaChangeFlagSeriaWarp,
		PreviousTown: 40, PreviousArea: 4,
	}, owner); err == nil {
		t.Fatal("expected refusal for dock warp to non-dock destination 39/0")
	}

	// 6. Philasia airship (76/0 @ 1783,300) authorizes warp to non-dock destinations
	//    (e.g. 6/0 or 40/6 with required level/quest).
	srcAirship := storage.WorldPosition{Town: 76, Area: 0, X: 1783, Y: 300}
	gotAir, err := proxSvc.Transition(95, srcAirship, protocol.AreaChangeRequest{
		Town: 40, Area: 6, X: 1689, Y: 167, Flag: protocol.AreaChangeFlagSeriaWarp,
		PreviousTown: 76, PreviousArea: 0,
	}, owner)
	if err != nil || gotAir.Town != 40 || gotAir.Area != 6 || gotAir.Return != nil {
		t.Fatalf("airship 76/0 -> 40/6 failed: pos=%+v err=%v", gotAir, err)
	}
	// Non-dock target from airship console (1/0 Silver Crown, Lv.1, no quest).
	if _, err := proxSvc.Transition(95, srcAirship, protocol.AreaChangeRequest{
		Town: 1, Area: 0, X: 500, Y: 250, Flag: protocol.AreaChangeFlagSeriaWarp,
		PreviousTown: 76, PreviousArea: 0,
	}, owner); err != nil {
		t.Fatalf("airship 76/0 -> 1/0 failed: %v", err)
	}
}

func TestAuraTeleportCrossTownClampAndLevelRefusal(t *testing.T) {
	cat := catalog.WorldCatalog{
		Areas: map[string]catalog.WorldArea{
			catalog.AreaKey(38, 1): {
				Town: 38, Area: 1, SeriaReturnWarp: true,
				Walkable: [][4]int32{{100, 100, 600, 300}},
			},
			catalog.AreaKey(40, 0): {
				Town: 40, Area: 0, MinimumLevel: 20,
				Walkable: [][4]int32{{1000, 200, 800, 200}},
			},
		},
	}
	svc := Service{Catalog: cat, Rules: Rules{RequirePortalProximity: true, PortalMargin: 48}}
	old := storage.WorldPosition{Town: 38, Area: 1, X: 400, Y: 250}

	// Slightly off-walkable coordinate (1859, 313) must clamp onto [1000, 200, 800, 200].
	got, err := svc.AuraTeleport(50, old, 40, 0, 1859, 313)
	if err != nil {
		t.Fatalf("AuraTeleport cross-town failed: %v", err)
	}
	if got.Town != 40 || got.Area != 0 || !Walkable(cat.Areas[catalog.AreaKey(40, 0)], got.X, got.Y) {
		t.Fatalf("unexpected clamped aura teleport position: %+v", got)
	}

	// Level requirement refusal must return ErrLevel.
	if _, err := svc.AuraTeleport(10, old, 40, 0, 1200, 300); !errors.Is(err, ErrLevel) {
		t.Fatalf("expected ErrLevel for level 10 -> 40/0 (min 20), got %v", err)
	}
}

func TestSignedNegativeWireCoordinatesAndCathedralRightPortal(t *testing.T) {
	neg2 := uint16(0xfffe)   // int16(-2) == 65534
	neg13 := uint16(0xfff3)  // int16(-13)
	neg20 := uint16(0xffec)  // int16(-20)
	neg200 := uint16(0xff38) // int16(-200)
	neg1 := uint16(0xffff)   // int16(-1)

	rect89_2 := [4]int32{-13, 256, 800, 140}
	if !Contains(rect89_2, neg2, 309, 0) {
		t.Fatalf("expected int16(-2) (wire %d) inside %v", neg2, rect89_2)
	}
	if Contains(rect89_2, neg200, 309, 0) {
		t.Fatalf("expected int16(-200) (wire %d) outside %v", neg200, rect89_2)
	}
	if Contains([4]int32{0, 0, 500, 500}, neg1, 100, 0) {
		t.Fatalf("expected int16(-1) (wire %d) outside [0,0,500,500]", neg1)
	}

	cat, err := catalog.LoadWorld("../../configs/us100/world.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	a89_2, ok := cat.Areas["89/2"]
	if !ok {
		t.Fatal("missing Cathedral right area 89/2 in world.generated.json")
	}
	if !Walkable(a89_2, neg2, 309) {
		t.Fatalf("expected (-2, 309) walkable in 89/2, walkable=%v", a89_2.Walkable)
	}

	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "cathedral_test.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	acctID, err := store.DevelopmentAccount(ctx, "cathedral-test")
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "Paladin",
		ConfigVersion: cat.Source.Checksum,
		State:         []byte(`{"level":86}`),
	}, 12)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AcceptQuest(ctx, acctID, role.ID, 3156, cat.Source.Checksum, 1, 100, nil, 0, "test-model"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CommitQuestReward(ctx, acctID, role.ID, 3156, cat.Source.Checksum, "test-model", "test-reward", func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
		return cur.State, json.RawMessage(`{}`), nil
	}); err != nil {
		t.Fatal(err)
	}
	owner := QuestAccess{Account: acctID, Character: role.ID}

	svc := Service{Store: store, Catalog: cat, Rules: Rules{RequirePortalProximity: true, PortalMargin: 48}}
	// Exact live captured transition: Remidia Basilica 89/0 (1012, 399) -> 89/2 (65534, 309).
	src := storage.WorldPosition{Town: 89, Area: 0, X: 1012, Y: 399}
	got, err := svc.Transition(86, src, protocol.AreaChangeRequest{
		Town: 89, Area: 2, X: neg2, Y: 309, PreviousTown: 89, PreviousArea: 0,
	}, owner)
	if err != nil {
		t.Fatalf("89/0 -> 89/2 failed: %v", err)
	}
	if got.Town != 89 || got.Area != 2 || got.X != neg2 || got.Y != 309 {
		t.Fatalf("unexpected 89/2 landing: %+v", got)
	}
	if err := svc.ValidatePosition(86, got, owner); err != nil {
		t.Fatalf("ValidatePosition on 89/2 (-2, 309) failed: %v", err)
	}

	// Transitioning back from 89/2 (-2, 309) through portal [-22, 249, 40, 120] to 89/0 succeeds.
	back, err := svc.Transition(86, got, protocol.AreaChangeRequest{
		Town: 89, Area: 0, X: 980, Y: 399, PreviousTown: 89, PreviousArea: 2,
	}, owner)
	if err != nil {
		t.Fatalf("89/2 -> 89/0 return failed: %v", err)
	}
	if back.Town != 89 || back.Area != 0 {
		t.Fatalf("unexpected 89/0 return landing: %+v", back)
	}

	// Landing slightly left of negative-origin walkable rect (-20, 309) clamps to (-13, 309).
	clamped, err := svc.Transition(86, src, protocol.AreaChangeRequest{
		Town: 89, Area: 2, X: neg20, Y: 309, PreviousTown: 89, PreviousArea: 0,
	}, owner)
	if err != nil {
		t.Fatalf("89/0 -> 89/2 clamped (-20, 309) failed: %v", err)
	}
	if clamped.X != neg13 || clamped.Y != 309 {
		t.Fatalf("expected clamp to (-13/0x%x, 309), got (0x%x/%d, %d)", neg13, clamped.X, int16(clamped.X), clamped.Y)
	}
}

func completeAreaNeedQuests(t *testing.T, ctx context.Context, store *storage.Store, acctID, roleID int64, cat catalog.WorldCatalog, keys ...string) {
	t.Helper()
	done := map[uint16]bool{}
	for _, key := range keys {
		a, ok := cat.Areas[key]
		if !ok {
			t.Fatalf("missing area %s", key)
		}
		for i := 0; i < len(a.Definition); i++ {
			tok := a.Definition[i]
			if tok.Type != 3 || (tok.Text != "[need quest]" && tok.Text != "[need quest or]") {
				continue
			}
			for i++; i < len(a.Definition) && a.Definition[i].Type != 3; i++ {
				if a.Definition[i].Type != 0 || a.Definition[i].Value <= 0 {
					continue
				}
				qid := uint16(a.Definition[i].Value)
				if done[qid] {
					continue
				}
				done[qid] = true
				if _, err := store.AcceptQuest(ctx, acctID, roleID, qid, cat.Source.Checksum, 1, 100, nil, 0, "test-model"); err != nil {
					t.Fatalf("accept quest %d for %s: %v", qid, key, err)
				}
				if _, err := store.CommitQuestReward(ctx, acctID, roleID, qid, cat.Source.Checksum, "test-model", "test-reward", func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
					return cur.State, json.RawMessage(`{}`), nil
				}); err != nil {
					t.Fatalf("complete quest %d for %s: %v", qid, key, err)
				}
				if tok.Text == "[need quest or]" {
					break
				}
			}
		}
	}
}

func TestLastSeriaRoomPersistenceAndExcludedPreTowns(t *testing.T) {
	cat, err := catalog.LoadWorld("../../configs/us100/world.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, excluded := range []uint32{12, 38, 44, 89} {
		if !cat.ExcludedPreTowns[excluded] {
			t.Fatalf("expected town %d in ExcludedPreTowns", excluded)
		}
	}
	for _, allowed := range []uint32{11, 18, 31, 39, 40, 54} {
		if cat.ExcludedPreTowns[allowed] {
			t.Fatalf("did not expect town %d in ExcludedPreTowns", allowed)
		}
	}

	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "last_seria.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	acctID, err := store.DevelopmentAccount(ctx, "last-seria-test")
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "RoomKeeper",
		ConfigVersion: cat.Source.Checksum,
		State:         []byte(`{"level":100}`),
	}, 12)
	if err != nil {
		t.Fatal(err)
	}
	completeAreaNeedQuests(t, ctx, store, acctID, role.ID, cat, "11/0", "12/0", "18/3", "31/1", "39/0", "40/0", "54/1", "89/0", "136/0")

	owner := QuestAccess{Account: acctID, Character: role.ID}
	svc := Service{Store: store, Catalog: cat, Rules: Rules{RequirePortalProximity: false, PortalMargin: 32}}
	fallback := storage.WorldPosition{Town: 38, Area: 0, X: 561, Y: 234}

	// 1. Visit Shonan 11/0 (updates LastSeria -> 38/1 Return=11/0), then walk to excluded Time Gate 12/0.
	st0, err := svc.Enter(ctx, acctID, role.ID, 100, fallback)
	if err != nil {
		t.Fatal(err)
	}
	at11, err := svc.AuraTeleport(100, st0.Position, 11, 0, 2012, 220, owner)
	if err != nil {
		t.Fatalf("AuraTeleport 11/0: %v", err)
	}
	if at11.LastSeria == nil || at11.LastSeria.Town != 38 || at11.LastSeria.Area != 1 || at11.LastSeria.Return == nil || at11.LastSeria.Return.Town != 11 {
		t.Fatalf("expected LastSeria anchored to 38/1->11/0, got %+v", at11.LastSeria)
	}
	at12, err := svc.Transition(100, at11, protocol.AreaChangeRequest{
		Town: 12, Area: 0, X: 662, Y: 183, PreviousTown: 11, PreviousArea: 0,
	}, owner)
	if err != nil {
		t.Fatalf("11/0 -> 12/0: %v", err)
	}
	if at12.LastSeria == nil || at12.LastSeria.Return == nil || at12.LastSeria.Return.Town != 11 || at12.LastSeria.Return.Area != 0 {
		t.Fatalf("excluded town 12/0 overwrote LastSeria: %+v", at12.LastSeria)
	}
	if _, err := store.SaveWorld(ctx, acctID, role.ID, st0, at12); err != nil {
		t.Fatal(err)
	}
	re1, err := svc.Enter(ctx, acctID, role.ID, 100, fallback)
	if err != nil {
		t.Fatal(err)
	}
	if re1.Position.Town != 38 || re1.Position.Area != 1 || re1.Position.Return == nil || re1.Position.Return.Town != 11 || re1.Position.Return.Area != 0 {
		t.Fatalf("re-entry after 12/0 expected 38/1->11/0, got %+v", re1.Position)
	}
	town, _, healed, err := svc.ResolveSeriaReturnTown(100, re1.Position, owner)
	if err != nil || town != 11 || healed {
		t.Fatalf("ResolveSeriaReturnTown got town=%d healed=%v err=%v", town, healed, err)
	}
	exit11, err := svc.Transition(100, re1.Position, protocol.AreaChangeRequest{
		Town: 11, Area: 0, X: 2012, Y: 220, Flag: protocol.AreaChangeFlagSeriaWarp, PreviousTown: 38, PreviousArea: 1,
	}, owner)
	if err != nil || exit11.Town != 11 || exit11.Area != 0 || exit11.Return != nil {
		t.Fatalf("exit 38/1 -> 11/0 failed: %+v err=%v", exit11, err)
	}

	// 2. Legacy DB recovery: saved directly at 12/0 (no LastSeria) -> BFS heals to 38/1->11/0.
	legacy12 := storage.WorldPosition{Town: 12, Area: 0, X: 153, Y: 269}
	stLegacy, err := store.SaveWorld(ctx, acctID, role.ID, re1, legacy12)
	if err != nil {
		t.Fatal(err)
	}
	reLegacy, err := svc.Enter(ctx, acctID, role.ID, 100, fallback)
	if err != nil {
		t.Fatal(err)
	}
	if reLegacy.Position.Town != 38 || reLegacy.Position.Area != 1 || reLegacy.Position.Return == nil || reLegacy.Position.Return.Town != 11 || reLegacy.Position.Return.Area != 0 {
		t.Fatalf("legacy 12/0 re-entry should heal to 38/1->11/0, got %+v", reLegacy.Position)
	}
	_ = stLegacy

	// Legacy DB recovery: stuck inside 38/1 with stale Return={12, 0} -> heals to 11/0.
	stuck38 := storage.WorldPosition{Town: 38, Area: 1, X: 545, Y: 290, Return: &storage.WorldReturn{Town: 12, Area: 0, X: 153, Y: 269}}
	if _, err := store.SaveWorld(ctx, acctID, role.ID, reLegacy, stuck38); err != nil {
		t.Fatal(err)
	}
	reStuck, err := svc.Enter(ctx, acctID, role.ID, 100, fallback)
	if err != nil {
		t.Fatal(err)
	}
	if reStuck.Position.Town != 38 || reStuck.Position.Area != 1 || reStuck.Position.Return == nil || reStuck.Position.Return.Town != 11 {
		t.Fatalf("stuck 38/1->12/0 should heal to 38/1->11/0, got %+v", reStuck.Position)
	}

	// 3. Shared-38/1 towns that also carry legacy [gate] maps land in 38/1 with seriaroomwarpinfo.etc area.
	curSt := reStuck
	for _, tc := range []struct {
		town uint32
		area uint32
	}{
		{18, 3},
		{54, 1},
		{31, 1},
	} {
		w := clientSeriaWarpTable[tc.town]
		pos := storage.WorldPosition{Town: tc.town, Area: tc.area, X: w.X, Y: w.Y}
		curSt, err = store.SaveWorld(ctx, acctID, role.ID, curSt, pos)
		if err != nil {
			t.Fatal(err)
		}
		entered, err := svc.Enter(ctx, acctID, role.ID, 100, fallback)
		if err != nil {
			t.Fatal(err)
		}
		curSt = entered
		if entered.Position.Town != 38 || entered.Position.Area != 1 || entered.Position.Return == nil || entered.Position.Return.Town != tc.town || entered.Position.Return.Area != tc.area {
			t.Fatalf("town %d/%d should enter 38/1->%d/%d, got %+v", tc.town, tc.area, tc.town, tc.area, entered.Position)
		}
		rt, _, _, err := svc.ResolveSeriaReturnTown(100, entered.Position, owner)
		if err != nil || rt != tc.town {
			t.Fatalf("ResolveSeriaReturnTown for %d/%d got %d err=%v", tc.town, tc.area, rt, err)
		}
		ex, err := svc.Transition(100, entered.Position, protocol.AreaChangeRequest{
			Town: tc.town, Area: tc.area, X: w.X, Y: w.Y, Flag: protocol.AreaChangeFlagSeriaWarp, PreviousTown: 38, PreviousArea: 1,
		}, owner)
		if err != nil || ex.Town != tc.town || ex.Area != tc.area || ex.Return != nil {
			t.Fatalf("bottom exit 38/1 -> %d/%d failed: %+v err=%v", tc.town, tc.area, ex, err)
		}
	}

	// 4. Switching Seria's Room via AuraTeleport updates LastSeria and persists through excluded towns (89/0, 136/0).
	at40, err := svc.AuraTeleport(100, at11, 40, 0, 470, 180, owner)
	if err != nil {
		t.Fatalf("AuraTeleport 40/0: %v", err)
	}
	if at40.LastSeria == nil || at40.LastSeria.Return == nil || at40.LastSeria.Return.Town != 40 {
		t.Fatalf("expected LastSeria updated to 40/0, got %+v", at40.LastSeria)
	}
	for _, excl := range []struct {
		town uint32
		area uint32
		x, y uint16
	}{
		{89, 0, 500, 300},
		{136, 0, 500, 300},
	} {
		atExcl, err := svc.AuraTeleport(100, at40, excl.town, excl.area, excl.x, excl.y, owner)
		if err != nil {
			t.Fatalf("AuraTeleport excluded %d/%d: %v", excl.town, excl.area, err)
		}
		if atExcl.LastSeria == nil || atExcl.LastSeria.Return == nil || atExcl.LastSeria.Return.Town != 40 {
			t.Fatalf("excluded %d/%d overwrote LastSeria: %+v", excl.town, excl.area, atExcl.LastSeria)
		}
		if _, err := store.SaveWorld(ctx, acctID, role.ID, curSt, atExcl); err != nil {
			t.Fatal(err)
		}
		reExcl, err := svc.Enter(ctx, acctID, role.ID, 100, fallback)
		if err != nil {
			t.Fatal(err)
		}
		curSt = reExcl
		if reExcl.Position.Town != 38 || reExcl.Position.Area != 1 || reExcl.Position.Return == nil || reExcl.Position.Return.Town != 40 {
			t.Fatalf("re-entry after excluded %d/%d expected 38/1->40/0, got %+v", excl.town, excl.area, reExcl.Position)
		}
	}
}

func TestEpisodeTownRoomForMemoryEntryMoveAndExit(t *testing.T) {
	cat, err := catalog.LoadWorld("../../configs/us100/world.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	ep82, ok := cat.EpisodeTowns[82]
	if !ok {
		t.Fatalf("expected Town 82 in EpisodeTowns, got %+v", cat.EpisodeTowns)
	}
	if ep82.ReturnNPC != 352 {
		t.Fatalf("expected Town 82 ReturnNPC=352, got %d", ep82.ReturnNPC)
	}
	if len(ep82.GuideQuests) != 2 || ep82.GuideQuests[0] != 6420 || ep82.GuideQuests[1] != 6423 {
		t.Fatalf("expected Town 82 GuideQuests=[6420 6423], got %v", ep82.GuideQuests)
	}
	ep75, ok := cat.EpisodeTowns[75]
	if !ok || ep75.ReturnNPC != 353 {
		t.Fatalf("expected Town 75 with ReturnNPC=353 in EpisodeTowns, got ok=%v %+v", ok, ep75)
	}

	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "episode_town.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	acctID, err := store.DevelopmentAccount(ctx, "ep-tester")
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "EpWalker",
		ConfigVersion: cat.Source.Checksum,
		State:         []byte(`{"level":100}`),
	}, 12)
	if err != nil {
		t.Fatal(err)
	}
	owner := QuestAccess{Account: acctID, Character: role.ID}
	svc := Service{Store: store, Catalog: cat, Rules: Rules{RequirePortalProximity: false, PortalMargin: 32}}
	setQuest := func(id uint16, status string) {
		t.Helper()
		if err := store.Database().Mutate(func(tx *db100.Tx) error {
			return tx.Put("character_quests", catalog.AreaKey(uint32(role.ID), uint32(id)), map[string]any{
				"character_id":   role.ID,
				"quest_id":       id,
				"status":         status,
				"progress":       0,
				"config_version": cat.Source.Checksum,
				"progress_model": "single-meet-npc-remaining-v1",
			})
		}); err != nil {
			t.Fatal(err)
		}
	}

	anchor := &storage.WorldSeriaAnchor{Town: 38, Area: 1, Return: &storage.WorldReturn{Town: 22, Area: 1, X: 929, Y: 220}}
	jelva := storage.WorldPosition{Town: 22, Area: 4, X: 566, Y: 251, LastSeria: anchor}
	enterReq := protocol.AreaChangeRequest{Town: 82, Area: 0, X: 383, Y: 240, PreviousTown: 22, PreviousArea: 4, Flag: 5}
	exitReq := protocol.AreaChangeRequest{Town: 22, Area: 4, X: 566, Y: 251, PreviousTown: 82, PreviousArea: 0, Flag: 5}

	// 22/4 requires [need quest] 3779 to enter back from 82/0.
	setQuest(3779, "completed")
	// 1. Before Q6420 is accepted or completed, entry must be rejected.
	if _, err := svc.Transition(100, jelva, enterReq, owner); err == nil {
		t.Fatal("expected entry to 82/0 rejected before Q6420")
	}

	// 2. When Q6420 is accepted, entry succeeds and preserves LastSeria.
	setQuest(6420, "accepted")
	in82, err := svc.Transition(100, jelva, enterReq, owner)
	if err != nil {
		t.Fatalf("expected entry to 82/0 with Q6420 accepted: %v", err)
	}
	if in82.Town != 82 || in82.Area != 0 || in82.LastSeria == nil || in82.LastSeria.Return == nil || in82.LastSeria.Return.Town != 22 {
		t.Fatalf("unexpected 82/0 state: %+v", in82)
	}

	// 3. When Q6420 is completed and Q6421/Q6422/Q6423 are active, entry STILL succeeds.
	setQuest(6420, "completed")
	setQuest(6421, "accepted")
	if _, err := svc.Transition(100, jelva, enterReq, owner); err != nil {
		t.Fatalf("expected entry to 82/0 with Q6420 completed & Q6421 accepted: %v", err)
	}
	setQuest(6421, "completed")
	setQuest(6422, "accepted")
	if _, err := svc.Transition(100, jelva, enterReq, owner); err != nil {
		t.Fatalf("expected entry to 82/0 with Q6420 completed & Q6422 accepted: %v", err)
	}
	setQuest(6422, "completed")
	setQuest(6423, "accepted")
	in82, err = svc.Transition(100, jelva, enterReq, owner)
	if err != nil {
		t.Fatalf("expected entry to 82/0 with Q6420 completed & Q6423 accepted: %v", err)
	}
	// Exit before Q6423 completes succeeds.
	outBefore, err := svc.Transition(100, in82, exitReq, owner)
	if err != nil || outBefore.Town != 22 || outBefore.Area != 4 {
		t.Fatalf("expected exit 82/0 -> 22/4 before Q6423 completion: out=%+v err=%v", outBefore, err)
	}

	// 4. Once Q6423 is completed, re-entry is rejected, in-area move succeeds, and exit succeeds.
	setQuest(6423, "completed")
	if _, err := svc.Transition(100, jelva, enterReq, owner); err == nil {
		t.Fatal("expected re-entry to 82/0 rejected after Q6423 completed")
	}
	moveIn82 := storage.WorldPosition{Town: 82, Area: 0, X: 200, Y: 250, LastSeria: anchor}
	if err := svc.ValidateInAreaMove(100, moveIn82); err != nil {
		t.Fatalf("expected ValidateInAreaMove in 82/0 to succeed after Q6423 completed: %v", err)
	}
	outAfter, err := svc.Transition(100, in82, exitReq, owner)
	if err != nil || outAfter.Town != 22 || outAfter.Area != 4 {
		t.Fatalf("expected exit 82/0 -> 22/4 after Q6423 completed: out=%+v err=%v", outAfter, err)
	}
	if outAfter.LastSeria == nil || outAfter.LastSeria.Return == nil || outAfter.LastSeria.Return.Town != 22 {
		t.Fatalf("expected exit from 82/0 to preserve LastSeria, got %+v", outAfter.LastSeria)
	}
}
