package main

import (
	"context"
	"dfolan/internal/catalog"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
	"dfolan/internal/world"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestSeriaBottomExitFlow(t *testing.T) {
	if !observedGameRequest(protocol.CmdSeriaReturnTown) {
		t.Fatalf("CMD %d must be in observedGameRequest", protocol.CmdSeriaReturnTown)
	}
	cat, err := catalog.LoadWorld("../../configs/us100/world.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "seria_exit.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	acctID, err := store.DevelopmentAccount(ctx, "seria-exit-test")
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "DawnWalker",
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
	svc := &world.Service{Store: store, Catalog: cat, Rules: world.Rules{RequirePortalProximity: false, PortalMargin: 32}}
	ws := &worldSession{service: svc, account: acctID}

	// Start in West Coast 40/0 -> Enter maps to Seria's Room 38/1 with Return={40,0,541,174}.
	if err := ws.enter(role, storage.WorldPosition{Town: 40, Area: 0, X: 541, Y: 174}); err != nil {
		t.Fatal(err)
	}
	if ws.state.Position.Town != 38 || ws.state.Position.Area != 1 || ws.state.Position.Return == nil || ws.state.Position.Return.Town != 40 {
		t.Fatalf("unexpected enter state: %+v", ws.state.Position)
	}

	var sent []outboundPacket
	send := func(kind byte, id uint16, payload []byte) error {
		sent = append(sent, outboundPacket{Kind: kind, ID: id, Payload: append([]byte(nil), payload...)})
		return nil
	}
	noopEvent := func(map[string]any) {}

	// 1. Client walks into bottom exit -> sends parameterless CMD 1418.
	if err := ws.handleSeriaReturnTown(send, noopEvent); err != nil {
		t.Fatalf("handleSeriaReturnTown: %v", err)
	}
	if len(sent) != 1 || sent[0].Kind != 1 || sent[0].ID != protocol.CmdSeriaReturnTown || len(sent[0].Payload) != 5 || sent[0].Payload[0] != 1 {
		t.Fatalf("unexpected ACK 1418: %+v", sent)
	}
	if gotTown := binary.LittleEndian.Uint32(sent[0].Payload[1:5]); gotTown != 40 {
		t.Fatalf("ACK 1418 town = %d, want 40", gotTown)
	}

	// 2. Client handler 0x1434b7270 -> 0x144e0be50 emits CMD 36 (Flag=5, TailFlags=[0,0])
	//    to West Coast (40, 0).
	sent = nil
	req := make([]byte, 24)
	binary.LittleEndian.PutUint32(req[0:4], 40)
	binary.LittleEndian.PutUint32(req[4:8], 0)
	binary.LittleEndian.PutUint16(req[8:10], 541)
	binary.LittleEndian.PutUint16(req[10:12], 174)
	req[12] = protocol.AreaChangeFlagSeriaWarp
	binary.LittleEndian.PutUint32(req[13:17], 38)
	binary.LittleEndian.PutUint16(req[17:19], 1)

	if err := ws.handle(36, req, send, noopEvent); err != nil {
		t.Fatalf("handle CMD 36 after ACK 1418: %v", err)
	}
	if ws.state.Position.Town != 40 || ws.state.Position.Area != 0 || ws.state.Position.Return != nil {
		t.Fatalf("unexpected post-exit position: %+v", ws.state.Position)
	}
	if len(sent) < 3 || sent[0].ID != 36 || sent[0].Payload[0] != 1 || sent[1].Kind != 0 || sent[1].ID != 23 {
		t.Fatalf("expected ACK 36 success + NOTI 23, got: %+v", sent)
	}
	i := 2
	for i < len(sent) && sent[i].Kind == 0 && sent[i].ID == 2 { // Town AI NOTI 2 user info
		i++
	}
	if i >= len(sent) || sent[i].Kind != 0 || sent[i].ID != 24 {
		t.Fatalf("expected ACK 36 + NOTI 23 + [Town AI NOTI 2...] + NOTI 24, got: %+v", sent)
	}
}

func TestSeriaBottomExitHealsExcludedPreTownReturn(t *testing.T) {
	cat, err := catalog.LoadWorld("../../configs/us100/world.generated.json")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	store, err := storage.Open(ctx, storage.Config{DBPath: filepath.Join(t.TempDir(), "seria_heal.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	acctID, err := store.DevelopmentAccount(ctx, "seria-heal-test")
	if err != nil {
		t.Fatal(err)
	}
	role, err := store.CreateCharacter(ctx, storage.Character{
		AccountID:     acctID,
		Name:          "TimeTraveler",
		ConfigVersion: cat.Source.Checksum,
		State:         []byte(`{"level":100}`),
	}, 12)
	if err != nil {
		t.Fatal(err)
	}
	// Complete quest 3616 so Shonan 11/0 passes ValidatePosition during BFS healing.
	if _, err := store.AcceptQuest(ctx, acctID, role.ID, 3616, cat.Source.Checksum, 1, 100, nil, 0, "test-model"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CommitQuestReward(ctx, acctID, role.ID, 3616, cat.Source.Checksum, "test-model", "test-reward", func(cur storage.Character) (json.RawMessage, json.RawMessage, error) {
		return cur.State, json.RawMessage(`{}`), nil
	}); err != nil {
		t.Fatal(err)
	}
	svc := &world.Service{Store: store, Catalog: cat, Rules: world.Rules{RequirePortalProximity: false, PortalMargin: 32}}
	ws := &worldSession{service: svc, account: acctID}

	// Simulate legacy DB state stuck inside 38/1 with excluded Time Gate Return={12, 0}.
	if _, err := store.LoadWorld(ctx, acctID, role.ID, storage.WorldPosition{Town: 38, Area: 1, X: 545, Y: 290, Return: &storage.WorldReturn{Town: 12, Area: 0, X: 153, Y: 269}}, cat.Source.Checksum); err != nil {
		t.Fatal(err)
	}
	ws.role, ws.level = role, 100
	ws.state, err = store.LoadWorld(ctx, acctID, role.ID, storage.WorldPosition{Town: 38, Area: 1, X: 545, Y: 290}, cat.Source.Checksum)
	if err != nil {
		t.Fatal(err)
	}

	var sent []outboundPacket
	send := func(kind byte, id uint16, payload []byte) error {
		sent = append(sent, outboundPacket{Kind: kind, ID: id, Payload: append([]byte(nil), payload...)})
		return nil
	}
	noopEvent := func(map[string]any) {}

	// 1. CMD 1418 heals Return 12/0 -> Shonan 11/0 (2012, 220) and returns town 11.
	if err := ws.handleSeriaReturnTown(send, noopEvent); err != nil {
		t.Fatalf("handleSeriaReturnTown: %v", err)
	}
	if len(sent) != 1 || sent[0].Kind != 1 || sent[0].ID != protocol.CmdSeriaReturnTown || len(sent[0].Payload) != 5 || sent[0].Payload[0] != 1 {
		t.Fatalf("unexpected ACK 1418: %+v", sent)
	}
	if gotTown := binary.LittleEndian.Uint32(sent[0].Payload[1:5]); gotTown != 11 {
		t.Fatalf("ACK 1418 town = %d, want 11", gotTown)
	}
	if ws.state.Position.Return == nil || ws.state.Position.Return.Town != 11 || ws.state.Position.Return.Area != 0 {
		t.Fatalf("expected healed Return 11/0, got %+v", ws.state.Position.Return)
	}

	// 2. Follow-up CMD 36 (Flag=5, TailFlags=[0,0]) to Shonan 11/0 succeeds.
	sent = nil
	req := make([]byte, 24)
	binary.LittleEndian.PutUint32(req[0:4], 11)
	binary.LittleEndian.PutUint32(req[4:8], 0)
	binary.LittleEndian.PutUint16(req[8:10], 2012)
	binary.LittleEndian.PutUint16(req[10:12], 220)
	req[12] = protocol.AreaChangeFlagSeriaWarp
	binary.LittleEndian.PutUint32(req[13:17], 38)
	binary.LittleEndian.PutUint16(req[17:19], 1)

	if err := ws.handle(36, req, send, noopEvent); err != nil {
		t.Fatalf("handle CMD 36 after healed ACK 1418: %v", err)
	}
	if ws.state.Position.Town != 11 || ws.state.Position.Area != 0 || ws.state.Position.Return != nil {
		t.Fatalf("unexpected post-exit position: %+v", ws.state.Position)
	}
}
