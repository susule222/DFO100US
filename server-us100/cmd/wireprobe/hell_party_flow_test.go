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
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func TestMinimalGatePreloadsPartyBeforeNoti27(t *testing.T) {
	conf := filepath.Join("..", "..", "configs", "us100")
	worldCat, err := catalog.LoadWorld(filepath.Join(conf, "world.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	base, err := catalog.LoadDungeons(filepath.Join(conf, "dungeons.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(context.Background(), storage.Config{DBPath: filepath.Join(t.TempDir(), "hell_gate.db"), SkipSeed: true})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := store.Database().Mutate(func(tx *db100.Tx) error {
		return tx.Put("characters", "1", map[string]any{
			"id":             1,
			"account_id":     1,
			"wire_id":        10,
			"config_version": base.Source.Checksum,
			"state":          map[string]any{"level": 86},
		})
	}); err != nil {
		t.Fatal(err)
	}

	gateArea, ok := worldCat.Areas[catalog.AreaKey(38, 2)]
	if !ok || len(gateArea.Walkable) == 0 {
		t.Fatal("missing Gran Floris dungeon gate area (38,2)")
	}
	w := worldSession{
		role:    storage.Character{ID: 1, WireID: 10, AccountID: 1},
		account: 1,
		level:   86,
		dungeons: &base,
		service: &world.Service{Catalog: worldCat, Store: store},
		gateSet: gateSetOptions{
			MinimalGate:    true,
			ReferenceOrder: true,
			GateAck:        true,
			EnterSelect:    true,
			PartyPreload:   true,
		},
	}
	w.state.Position = storage.WorldPosition{
		Town: gateArea.Town,
		Area: gateArea.Area,
		X:    uint16(gateArea.Walkable[0][0] + 1),
		Y:    uint16(gateArea.Walkable[0][1] + 1),
	}

	plan, err := w.dungeonGateAt(make([]byte, 8), time.Now())
	if err != nil {
		t.Fatalf("dungeonGateAt failed: %v", err)
	}
	noti9Idx, noti27Idx := -1, -1
	for i, pkt := range plan {
		if pkt.Kind == 0 && pkt.ID == 9 && noti9Idx < 0 {
			noti9Idx = i
		}
		if pkt.Kind == 0 && pkt.ID == 27 && noti27Idx < 0 {
			noti27Idx = i
		}
	}
	if noti9Idx < 0 || noti27Idx < 0 || noti9Idx >= noti27Idx {
		t.Fatalf("MinimalGate with PartyPreload must send NOTI 9 before NOTI 27 (got noti9=%d noti27=%d)", noti9Idx, noti27Idx)
	}
	if !w.soloPartyReady {
		t.Fatal("expected w.soloPartyReady == true after solo MinimalGate preload")
	}
}

func TestSyncAIPartyLevelPacketsClampsGap(t *testing.T) {
	conf := filepath.Join("..", "..", "configs", "us100")
	charsCat, err := catalog.LoadCharacters(filepath.Join(conf, "characters.generated.json"))
	if err != nil {
		t.Fatal(err)
	}
	mgr := newTownAIManager(nil, charsCat, 42)
	ai := mgr.spawnRandomAIWithLevelRange(1, 0, 100, 100, 100, 100)
	if ai.Level != 100 {
		t.Fatalf("expected AI level 100, got %d", ai.Level)
	}
	w := worldSession{
		role:    storage.Character{ID: 1, WireID: 10, AccountID: 1},
		level:   86,
		channelCtx: [2]byte{1, 1},
	}
	st := w.aiState()
	st.townAI = mgr
	st.party = []uint16{ai.ActorID}
	st.inParty = true

	pkts := w.syncAIPartyLevelPackets()
	if len(pkts) != 1 || pkts[0].Kind != 0 || pkts[0].ID != 2 {
		t.Fatalf("expected 1 NOTI 2 level sync packet, got %+v", pkts)
	}
	if ai.Level != 86 {
		t.Fatalf("expected AI level clamped to 86, got %d", ai.Level)
	}
	if again := w.syncAIPartyLevelPackets(); len(again) != 0 {
		t.Fatalf("expected no further level sync packets, got %d", len(again))
	}
}

func TestHellPillarDeathAckInHellRoom(t *testing.T) {
	w := worldSession{
		role: storage.Character{ID: 1, WireID: 10, AccountID: 1},
		activeDungeon: &dungeon.Session{
			RunID:       "hell-pillar-test",
			HellMode:    true,
			HasHellRoom: true,
			HellRoom:    [2]byte{3, 1},
			Room:        catalog.DungeonRoom{X: 3, Y: 1, Map: 21420},
			Loaded:      true,
			Dead:        map[uint16]bool{},
		},
	}
	death := make([]byte, 64)
	binary.LittleEndian.PutUint32(death[0:4], dungeon.HellGatePillarTemplate)
	binary.LittleEndian.PutUint16(death[4:6], 10)
	pkts, err := w.monsterDeathAt(death, time.Now())
	if err != nil {
		t.Fatalf("pillar death should succeed, got %v", err)
	}
	if len(pkts) != 1 || pkts[0].Kind != 1 || pkts[0].ID != 39 {
		t.Fatalf("unexpected pillar ack packets: %+v", pkts)
	}
	// Suppress unused import check if needed.
	_ = json.RawMessage(nil)
	_ = character.ExperiencePayload
	_ = protocol.DungeonSelection{}
}
