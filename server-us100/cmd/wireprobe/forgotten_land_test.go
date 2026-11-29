package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/character"
	"dfolan/internal/db100"
	"dfolan/internal/dungeon"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"dfolan/internal/world"
	"encoding/binary"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func makeMoveCmd45(x, y byte) []byte {
	p := make([]byte, 144)
	p[0], p[1] = x, y
	return p
}

func makeMonsterDeathCmd39(entity uint16, killer uint16) []byte {
	p := make([]byte, 64)
	binary.LittleEndian.PutUint32(p[0:], uint32(entity))
	binary.LittleEndian.PutUint16(p[4:], killer)
	return p
}

func makeBossCheckCmd117(actor, target uint16) []byte {
	p := make([]byte, 16)
	binary.LittleEndian.PutUint16(p[0:], actor)
	binary.LittleEndian.PutUint16(p[2:], target)
	return p
}

func TestForgottenLandEndToEnd(t *testing.T) {
	dc, err := catalog.LoadDungeons("../../configs/us100/dungeons.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	wc, err := catalog.LoadWorld("../../configs/us100/world.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	if dc.Source.Checksum != wc.Source.Checksum {
		t.Fatalf("checksum mismatch: dungeons=%s world=%s", dc.Source.Checksum, wc.Source.Checksum)
	}

	d4000, ok := dc.Dungeons[4000]
	if !ok {
		t.Fatal("dungeon 4000 missing from dungeons.generated.json")
	}
	if d4000.MinimumLevel != 25 || d4000.BasisLevel != 85 || !d4000.NoFatigue || !d4000.MoveEvenEnemy || !d4000.MovableEvenBossDie || !d4000.IsLostLand() {
		t.Fatalf("unexpected dungeon 4000 flags: minLv=%d basis=%d noFatigue=%v moveEven=%v movableBoss=%v type=%q",
			d4000.MinimumLevel, d4000.BasisLevel, d4000.NoFatigue, d4000.MoveEvenEnemy, d4000.MovableEvenBossDie, d4000.DungeonType)
	}
	if len(d4000.Mazes) == 0 || len(d4000.Mazes[0].Rooms) != 86 || len(d4000.Warps) == 0 {
		t.Fatalf("unexpected dungeon 4000 geometry: mazes=%d warps=%d", len(d4000.Mazes), len(d4000.Warps))
	}
	if err = dungeon.CheckEntryRoute(dc, d4000, d4000.Mazes[0]); err != nil {
		t.Fatalf("dungeon 4000 CheckEntryRoute: %v", err)
	}

	store, err := storage.Open(context.Background(), storage.Config{DBPath: filepath.Join(t.TempDir(), "fl.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = store.Database().Mutate(func(tx *db100.Tx) error {
		if e := tx.Put("characters", "1", map[string]any{
			"id":             1,
			"account_id":     1,
			"wire_id":        1,
			"config_version": dc.Source.Checksum,
			"state":          map[string]any{"level": 50},
		}); e != nil {
			return e
		}
		return tx.Put("character_quests", "1/3156", map[string]any{
			"character_id":   1,
			"quest_id":       3156,
			"config_version": dc.Source.Checksum,
			"status":         "completed",
		})
	}); err != nil {
		t.Fatal(err)
	}
	fatigueSvc := &character.FatigueService{
		Store: store,
		Rules: character.FatigueRules{
			DailyLimit: 156,
			RoomCost:   1,
			Timezone:   "UTC",
			ResetHour:  6,
			Source:     "test",
		},
		Location: time.UTC,
	}

	area, ok := wc.Areas[catalog.AreaKey(40, 0)]
	if !ok {
		t.Fatal("town 40 area 0 missing from world catalog")
	}
	w := worldSession{
		role:      storage.Character{ID: 1, WireID: 1, AccountID: 1},
		account:   1,
		level:     50,
		dungeons:  &dc,
		fatigue:   fatigueSvc,
		service:   &world.Service{Catalog: wc, Store: store},
	}
	w.state.Position = storage.WorldPosition{Town: 40, Area: 0, X: uint16(area.Walkable[0][0] + 1), Y: uint16(area.Walkable[0][1] + 1)}
	w.gateSet.MinimalGate = true
	w.gateSet.ReferenceOrder = true
	w.gateSet.GateAck = true
	w.gateSet.EnterSelect = true

	// 1. CMD 15 at West Coast Joah Ferrero gate must include 4000 in NOTI 5 and send NOTI 537 (4000, 1, 1) before NOTI 27.
	gatePlan, err := w.dungeonGate(make([]byte, 8))
	if err != nil {
		t.Fatalf("dungeonGate: %v", err)
	}
	var sawAck15, sawPerm4000, sawDaily11, sawNoti27 bool
	for _, pkt := range gatePlan {
		switch pkt.ID {
		case 15:
			sawAck15 = true
		case 5:
			for i := 2; i+5 <= len(pkt.Payload); i += 5 {
				if binary.LittleEndian.Uint32(pkt.Payload[i:]) == 4000 {
					sawPerm4000 = true
				}
			}
		case protocol.NotiDungeonDailyEnterCount:
			if sawNoti27 {
				t.Fatal("NOTI 537 arrived after NOTI 27")
			}
			if len(pkt.Payload) == 6 && binary.LittleEndian.Uint32(pkt.Payload[0:]) == 4000 && pkt.Payload[4] == 1 && pkt.Payload[5] == 1 {
				sawDaily11 = true
			}
		case 27:
			sawNoti27 = true
		}
	}
	if !sawAck15 || !sawPerm4000 || !sawDaily11 || !sawNoti27 {
		t.Fatalf("missing gate packets: ack15=%v perm4000=%v daily11=%v noti27=%v", sawAck15, sawPerm4000, sawDaily11, sawNoti27)
	}

	// 2. CMD 16 selects Forgotten Land (SSO=1) and emits NOTI 537 (4000, 0, 0), NOTI 28, NOTI 29.
	sel := make([]byte, 17)
	binary.LittleEndian.PutUint32(sel[0:], 4000)
	sel[8] = 1
	binary.LittleEndian.PutUint16(sel[9:], 0xffff)
	run, selPlan, err := w.selectDungeon(sel)
	if err != nil {
		t.Fatalf("selectDungeon(4000): %v", err)
	}
	if run.Room.X != 9 || run.Room.Y != 6 || run.Room.Map != 11200 {
		t.Fatalf("unexpected start room: %+v", run.Room)
	}
	var sawDaily00 bool
	for _, pkt := range selPlan {
		if pkt.Kind == 0 && pkt.ID == protocol.NotiDungeonDailyEnterCount {
			if len(pkt.Payload) == 6 && binary.LittleEndian.Uint32(pkt.Payload[0:]) == 4000 && pkt.Payload[4] == 0 && pkt.Payload[5] == 0 {
				sawDaily00 = true
			}
		}
	}
	if !sawDaily00 {
		t.Fatal("selectDungeon did not emit NOTI 537 (4000, 0, 0)")
	}
	if len(selPlan) < 3 || selPlan[len(selPlan)-2].ID != 28 || selPlan[len(selPlan)-1].ID != 29 {
		t.Fatalf("unexpected tail packets in selectDungeon: %v", selPlan)
	}
	w.activeDungeon = run

	// 3. CMD 37 marks room loaded and costs 0 fatigue.
	if _, err = w.finishDungeonLoading(make([]byte, 16)); err != nil {
		t.Fatalf("finishDungeonLoading: %v", err)
	}
	w.activeDungeon.Loaded = true
	fpState, err := fatigueSvc.State(context.Background(), 1, 1, time.Now())
	if err != nil || fpState.Used != 0 {
		t.Fatalf("expected 0 fatigue consumed in Lost Land, got used=%d err=%v", fpState.Used, err)
	}

	// 4. CMD 45 adjacent move (9,6) -> (8,6) succeeds even with living enemies in (9,6).
	if len(w.activeDungeon.LivingMonsters()) == 0 {
		t.Fatal("expected living monsters in start room (9,6)")
	}
	next, _, err := w.moveDungeonRoom(makeMoveCmd45(8, 6))
	if err != nil || next.Room.X != 8 || next.Room.Y != 6 {
		t.Fatalf("adjacent move with live enemies failed: next=%+v err=%v", next, err)
	}
	w.activeDungeon = next
	w.activeDungeon.Loaded = true

	// 5. CMD 45 portal warp (8,6) -> (1,6) succeeds.
	next, _, err = w.moveDungeonRoom(makeMoveCmd45(1, 6))
	if err != nil || next.Room.X != 1 || next.Room.Y != 6 {
		t.Fatalf("warp move (8,6)->(1,6) failed: next=%+v err=%v", next, err)
	}
	w.activeDungeon = next
	w.activeDungeon.Loaded = true

	// 6. CMD 45 invalid non-adjacent non-warp move (1,6) -> (4,2) must fail before wildcard warp test? Wait: (-1,-1)->(4,2) is a wildcard warp!
	// Use (1,6) -> (0,9) which is neither adjacent nor a warp target.
	if _, _, err = w.moveDungeonRoom(makeMoveCmd45(0, 9)); err == nil {
		t.Fatal("accepted non-adjacent non-warp move (1,6)->(0,9)")
	}

	// 7. CMD 45 wildcard warp (-1,-1) -> (4,2) succeeds.
	next, _, err = w.moveDungeonRoom(makeMoveCmd45(4, 2))
	if err != nil || next.Room.X != 4 || next.Room.Y != 2 {
		t.Fatalf("wildcard warp ->(4,2) failed: next=%+v err=%v", next, err)
	}
	w.activeDungeon = next
	w.activeDungeon.Loaded = true

	// 8. Navigate to Snow Mountain room (2,6) map 38030 (uses team 150) via wildcard (5,5)->(5,6)->(4,6)->(3,6)->(2,6)
	for _, step := range [][2]byte{{5, 5}, {5, 6}, {4, 6}, {3, 6}, {2, 6}} {
		next, _, err = w.moveDungeonRoom(makeMoveCmd45(step[0], step[1]))
		if err != nil {
			t.Fatalf("move to %v failed: %v", step, err)
		}
		w.activeDungeon = next
		w.activeDungeon.Loaded = true
	}
	if w.activeDungeon.Room.Map != 38030 {
		t.Fatalf("expected map 38030 at (2,6), got %d", w.activeDungeon.Room.Map)
	}

	// 9. Kill a monster in Snow Mountain room (2,6) + verify BossCheck in Lost Land does not error or complete run.
	if len(w.activeDungeon.Monsters) == 0 {
		t.Fatal("expected monsters in map 38030")
	}
	targetMonster := w.activeDungeon.Monsters[0].Entity
	if _, err = w.monsterDeath(makeMonsterDeathCmd39(targetMonster, w.role.WireID)); err != nil {
		t.Fatalf("killing monster in Lost Land failed: %v", err)
	}
	if _, err = w.bossCheck(makeBossCheckCmd117(w.role.WireID, targetMonster)); err != nil {
		t.Fatalf("BossCheck in Lost Land failed: %v", err)
	}
	if w.activeDungeon.Completed() {
		t.Fatal("Forgotten Land run must not auto-complete on BossCheck")
	}

	// 10. CMD 42 exits cleanly to Town 40 Area 0.
	leavePlan, err := w.leaveDungeon()
	if err != nil || len(leavePlan) < 3 || leavePlan[0].ID != 42 {
		t.Fatalf("leaveDungeon failed: plan=%v err=%v", leavePlan, err)
	}
	w.activeDungeon = nil

	// 11. Same-day CMD 15 now reports 0/1 and second CMD 16 is refused with ErrDungeonDailyLimitReached.
	gatePlan2, err := w.dungeonGate(make([]byte, 8))
	if err != nil {
		t.Fatalf("second dungeonGate: %v", err)
	}
	var sawZero bool
	for _, pkt := range gatePlan2 {
		if pkt.ID == protocol.NotiDungeonDailyEnterCount && len(pkt.Payload) == 6 && binary.LittleEndian.Uint32(pkt.Payload[0:]) == 4000 && pkt.Payload[4] == 0 && pkt.Payload[5] == 0 {
			sawZero = true
		}
	}
	if !sawZero {
		t.Fatal("second dungeonGate did not report 0/1 remaining entries")
	}
	if _, _, err = w.selectDungeon(sel); !errors.Is(err, storage.ErrDungeonDailyLimitReached) {
		t.Fatalf("second selectDungeon error=%v, want ErrDungeonDailyLimitReached", err)
	}
}
